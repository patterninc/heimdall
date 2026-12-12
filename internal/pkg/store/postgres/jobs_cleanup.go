package postgres

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/patterninc/heimdall/pkg/object/job"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// routineCleanup is the id of the CLEANUP routine type: a janitor holds the job's active_jobs row.
const routineCleanup = 2

//go:embed queries/cleanup/stale_and_canceling_jobs_select.sql
var queryStaleAndCancelingJobsSelect string

//go:embed queries/cleanup/active_jobs_release.sql
var queryActiveJobsRelease string

//go:embed queries/cleanup/active_jobs_claim.sql
var queryActiveJobsClaim string

//go:embed queries/cleanup/active_jobs_heartbeat.sql
var queryActiveJobsHeartbeat string

//go:embed queries/cleanup/active_jobs_delete.sql
var queryActiveJobsDelete string

//go:embed queries/cleanup/jobs_set_canceled.sql
var queryJobsSetCanceled string

//go:embed queries/cleanup/jobs_set_failed.sql
var queryJobsSetFailed string

//go:embed queries/retention/old_jobs_cluster_tags_delete.sql
var queryOldJobsClusterTagsDelete string

//go:embed queries/retention/old_jobs_command_tags_delete.sql
var queryOldJobsCommandTagsDelete string

//go:embed queries/retention/old_jobs_tags_delete.sql
var queryOldJobsTagsDelete string

//go:embed queries/retention/old_jobs_delete.sql
var queryOldJobsDelete string

//go:embed queries/retention/old_job_biggest_id.sql
var queryOldJobsBiggestID string

// queriesForOldJobsCleanup delete finished jobs past retention, tags first.
var queriesForOldJobsCleanup = []string{
	queryOldJobsClusterTagsDelete,
	queryOldJobsCommandTagsDelete,
	queryOldJobsTagsDelete,
	queryOldJobsDelete,
}

func (s *jobStore) ClaimForCleanup(ctx context.Context, req plugin.CleanupRequest) (*plugin.CleanupClaims, error) {

	staleAfter, awolAfter := seconds(req.StaleAfter), seconds(req.AWOLAfter)

	sess, err := s.db.NewSessionContext(ctx, true)
	if err != nil {
		return nil, fmt.Errorf("new_session: %w", err)
	}
	defer sess.Close()

	candidates, err := cleanupCandidates(sess, staleAfter, req.Limit, awolAfter)
	if err != nil {
		return nil, err
	}

	claims := &plugin.CleanupClaims{Found: len(candidates) > 0}
	for _, c := range candidates {
		switch req.Decide(c) {
		case plugin.Release:
			if _, err := sess.Exec(queryActiveJobsRelease, c.Job.SystemID); err != nil {
				return nil, fmt.Errorf("release: %w", err)
			}
		case plugin.Claim:
			held, err := claimForCleanup(sess, c.Job.SystemID, req.Agent, staleAfter)
			if err != nil {
				return nil, err
			}
			if held {
				claims.Claimed = append(claims.Claimed, c.Job)
			}
		case plugin.End:
			// claim first, so the job is ended only if no one took it after it was picked
			held, err := claimForCleanup(sess, c.Job.SystemID, req.Agent, staleAfter)
			if err != nil {
				return nil, err
			}
			if !held {
				continue
			}
			if err := finalizeCleanup(sess, req.Agent, c.Job.SystemID); err != nil {
				return nil, err
			}
			claims.Ended = append(claims.Ended, c.Job)
		}
	}

	if err := sess.Commit(); err != nil {
		return nil, fmt.Errorf("commit: %w", err)
	}

	return claims, nil

}

// cleanupCandidates picks up to limit stale and canceling jobs and locks them until the session ends.
func cleanupCandidates(sess *Session, staleAfter, limit, awolAfter int) ([]plugin.CleanupCandidate, error) {

	rows, err := sess.Query(queryStaleAndCancelingJobsSelect, staleAfter, limit, awolAfter)
	if err != nil {
		return nil, fmt.Errorf("query_stale_and_canceling_jobs_select: %w", err)
	}
	defer rows.Close()

	var candidates []plugin.CleanupCandidate
	for rows.Next() {
		c, routine := plugin.CleanupCandidate{Job: &job.Job{}}, 0
		j := c.Job
		if err := rows.Scan(&j.SystemID, &j.ID, &j.Status, &j.CommandID, &j.CommandName, &j.ClusterID, &j.ClusterName, &c.AWOL, &routine, &c.Attempts); err != nil {
			return nil, fmt.Errorf("scan: %w", err)
		}
		c.Cleaning = routine == routineCleanup
		candidates = append(candidates, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("rows: %w", err)
	}

	return candidates, nil

}

// claimForCleanup claims a job for the agent's cleanup. It returns false when someone else holds
// the job: another janitor or an agent claimed it after it was picked.
func claimForCleanup(sess *Session, systemJobID int64, agent string, staleAfter int) (bool, error) {

	row, err := sess.QueryRow(queryActiveJobsClaim, systemJobID, agent, staleAfter)
	if err != nil {
		return false, fmt.Errorf("claim: %w", err)
	}
	var attempts int
	if err := row.Scan(&attempts); errors.Is(err, sql.ErrNoRows) {
		return false, nil
	} else if err != nil {
		return false, fmt.Errorf("claim: %w", err)
	}

	return true, nil

}

func (s *jobStore) HeartbeatCleanup(ctx context.Context, agent string, systemJobIDs []int64) error {

	sess, err := s.db.NewSessionContext(ctx, false)
	if err != nil {
		return fmt.Errorf("new_session: %w", err)
	}
	defer sess.Close()

	// one failed refresh doesn't stop the others
	var errs []error
	for _, id := range systemJobIDs {
		if _, err := sess.Exec(queryActiveJobsHeartbeat, id, agent); err != nil {
			errs = append(errs, fmt.Errorf("heartbeat job %d: %w", id, err))
		}
	}

	return errors.Join(errs...)

}

func (s *jobStore) FinalizeCleanup(ctx context.Context, agent string, systemJobIDs []int64) error {

	if len(systemJobIDs) == 0 {
		return nil
	}

	sess, err := s.db.NewSessionContext(ctx, true)
	if err != nil {
		return fmt.Errorf("new_session: %w", err)
	}
	defer sess.Close()

	if err := finalizeCleanup(sess, agent, systemJobIDs...); err != nil {
		return err
	}
	if err := sess.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}

	return nil

}

// finalizeCleanup ends the jobs the agent still holds for cleanup: a canceling job is canceled, an
// accepted or running one is failed, and the claim is removed. A job whose agent finished it, or
// whose claim another janitor took over, is left alone. Jobs are locked in id order, the order the
// janitor picks them in.
func finalizeCleanup(sess *Session, agent string, systemJobIDs ...int64) error {

	for _, id := range slices.Sorted(slices.Values(systemJobIDs)) {
		if err := lockJob(sess, id); err != nil {
			return err
		}
		for _, q := range []string{queryJobsSetCanceled, queryJobsSetFailed, queryActiveJobsDelete} {
			if _, err := sess.Exec(q, id, agent); err != nil {
				return fmt.Errorf("finalize job %d: %w", id, err)
			}
		}
	}

	return nil

}

func (s *jobStore) DeleteFinished(ctx context.Context, before time.Time) error {

	sess, err := s.db.NewSessionContext(ctx, false)
	if err != nil {
		return err
	}
	defer sess.Close()

	cutoff := before.Unix()

	// get biggest ID of old jobs
	row, err := sess.QueryRow(queryOldJobsBiggestID, cutoff)
	if err != nil {
		return fmt.Errorf("failed to get biggest ID of old jobs: %w", err)
	}

	var biggestID sql.NullInt64
	if err := row.Scan(&biggestID); err != nil {
		if err == sql.ErrNoRows {
			return nil
		}
		return fmt.Errorf("failed to get biggest ID of old jobs: %w", err)
	}

	if !biggestID.Valid || biggestID.Int64 == 0 {
		return nil
	}

	// remove finished jobs past retention, tags first, in batches
	for _, q := range queriesForOldJobsCleanup {
		for {
			affectedRows, err := sess.Exec(q, biggestID.Int64, cutoff)
			if err != nil {
				return err
			}
			if affectedRows == 0 {
				break
			}
		}
	}

	return nil

}

// seconds is d in whole seconds, as the schema keeps heartbeats.
func seconds(d time.Duration) int {
	return int(d / time.Second)
}
