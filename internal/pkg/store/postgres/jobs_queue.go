package postgres

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"time"

	"github.com/hladush/go-telemetry/pkg/telemetry"
	"github.com/lib/pq"

	"github.com/patterninc/heimdall/pkg/object/job"
	jobStatus "github.com/patterninc/heimdall/pkg/object/job/status"
	"github.com/patterninc/heimdall/pkg/plugin"
)

//go:embed queries/job/active_select.sql
var queryActiveJobSelect string

//go:embed queries/job/status_batch_update.sql
var queryJobStatusBatchUpdate string

//go:embed queries/job/status_update.sql
var queryJobStatusUpdate string

//go:embed queries/job/running_update.sql
var queryJobRunningUpdate string

//go:embed queries/job/canceling_update.sql
var queryJobCancelingUpdate string

//go:embed queries/job/active_delete.sql
var queryActiveJobDelete string

//go:embed queries/job/active_release.sql
var queryActiveJobRelease string

//go:embed queries/job/active_keepalive.sql
var queryActiveJobKeepalive string

//go:embed queries/job/lock.sql
var queryJobLock string

var (
	getAsyncJobsMethod         = telemetry.NewMethod("db_connection", "get_async_jobs")
	updateAsyncJobStatusMethod = telemetry.NewMethod("db_connection", "update_async_job_status")
)

func (s *jobStore) Claim(ctx context.Context, agent string, limit int) ([]*job.Job, error) {

	defer getAsyncJobsMethod.RecordLatency(time.Now())
	getAsyncJobsMethod.CountRequest()

	sess, err := s.db.NewSessionContext(ctx, true)
	if err != nil {
		getAsyncJobsMethod.LogAndCountError(err, "new_session")
		return nil, err
	}
	defer sess.Close()

	rows, err := sess.Query(queryActiveJobSelect, limit, agent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type claimed struct {
		j       *job.Job
		context string
	}

	var batch []claimed
	for rows.Next() {
		c := claimed{j: &job.Job{}}
		j := c.j
		if err := rows.Scan(&j.SystemID, &j.CommandID, &j.ClusterID, &j.Status, &j.ID, &j.Name,
			&j.Version, &j.Description, &c.context, &j.User, &j.IsSync, &j.CreatedAt, &j.UpdatedAt, &j.StoreResultSync); err != nil {
			return nil, err
		}
		batch = append(batch, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()

	result := make([]*job.Job, 0, len(batch))
	var accepted []int64
	for _, c := range batch {
		if err := readJobDetails(sess, c.j, c.context, ``); err != nil {
			return nil, err
		}
		result = append(result, c.j)
		// a RUNNING job was released by the janitor for another agent to resume: it stays RUNNING
		if c.j.Status != jobStatus.Running {
			accepted = append(accepted, c.j.SystemID)
		}
	}

	if len(accepted) > 0 {
		if _, err := sess.Exec(queryJobStatusBatchUpdate, jobStatus.Accepted, pq.Array(accepted)); err != nil {
			return nil, err
		}
	}

	if err := sess.Commit(); err != nil {
		getAsyncJobsMethod.LogAndCountError(err, "commit")
		return nil, err
	}

	getAsyncJobsMethod.CountSuccess()
	return result, nil

}

func (s *jobStore) SetRunning(ctx context.Context, agent string, j *job.Job) error {

	sess, err := s.db.NewSessionContext(ctx, true)
	if err != nil {
		return err
	}
	defer sess.Close()

	if err := lockJob(sess, j.SystemID); err != nil {
		return err
	}

	// only the agent that holds the job's run claim starts it, and only an ACCEPTED or RUNNING job:
	// one canceled or ended since it was claimed doesn't run
	updated, err := sess.Exec(queryJobRunningUpdate, attributesJSON(j), j.SystemID, agent)
	if err != nil {
		return err
	}
	if updated == 0 {
		return fmt.Errorf("set job %d running: %w", j.SystemID, notRunningReason(sess, j))
	}

	return sess.Commit()

}

// notRunningReason says why SetRunning changed nothing: ErrJobNotRunnable for a job that can't run
// any more, ErrLeaseLost for one that could but another holder has. Either way the agent mustn't
// run it, so a status that changes after the update is harmless.
func notRunningReason(sess *Session, j *job.Job) error {

	row, err := sess.QueryRow(queryJobStatusSelect, j.ID)
	if err != nil {
		return fmt.Errorf("%w (status: %v)", plugin.ErrJobNotRunnable, err)
	}

	current := &job.Job{}
	if err := row.Scan(&current.Status, &current.Error, &current.UpdatedAt, &current.User); err != nil {
		return fmt.Errorf("%w (status: %v)", plugin.ErrJobNotRunnable, err)
	}
	if current.Status == jobStatus.Accepted || current.Status == jobStatus.Running {
		return plugin.ErrLeaseLost
	}

	return plugin.ErrJobNotRunnable

}

func (s *jobStore) Finish(ctx context.Context, agent string, j *job.Job) error {

	defer updateAsyncJobStatusMethod.RecordLatency(time.Now())
	updateAsyncJobStatusMethod.CountRequest()

	if !j.Status.IsFinal() && j.Status != jobStatus.Canceling {
		err := fmt.Errorf("finish job %d: status %d is neither final nor CANCELING", j.SystemID, j.Status)
		updateAsyncJobStatusMethod.LogAndCountError(err, "status_check")
		return err
	}

	sess, err := s.db.NewSessionContext(ctx, true)
	if err != nil {
		updateAsyncJobStatusMethod.LogAndCountError(err, "new_session")
		return err
	}
	defer sess.Close()

	if err := finish(sess, agent, j); err != nil {
		updateAsyncJobStatusMethod.LogAndCountError(err, "finish")
		return err
	}

	if err := sess.Commit(); err != nil {
		updateAsyncJobStatusMethod.LogAndCountError(err, "commit")
		return err
	}

	updateAsyncJobStatusMethod.CountSuccess()
	return nil

}

// finish records a job's outcome for the agent that runs it. It acts only while the agent still
// holds its run claim, and checks that claim in the same statement that gives it up: a final status
// takes the job off the queue, and CANCELING releases it for the janitor to run its plugin's
// Cleanup and end it CANCELED. A claim the agent has lost (to the janitor, or to another agent the
// janitor released the job to) belongs to its new holder, so nothing changes: ErrLeaseLost.
func finish(sess *Session, agent string, j *job.Job) error {

	if err := lockJob(sess, j.SystemID); err != nil {
		return err
	}

	if j.Status.IsFinal() {
		deleted, err := sess.Exec(queryActiveJobDelete, j.SystemID, agent)
		if err != nil {
			return fmt.Errorf("active_delete: %w", err)
		}
		if deleted == 0 {
			return fmt.Errorf("finish job %d: %w", j.SystemID, plugin.ErrLeaseLost)
		}
		if _, err := sess.Exec(queryJobStatusUpdate, j.Status, j.Error, attributesJSON(j), j.SystemID); err != nil {
			return fmt.Errorf("status_update: %w", err)
		}
		return nil
	}

	released, err := sess.Exec(queryActiveJobRelease, j.SystemID, agent)
	if err != nil {
		return fmt.Errorf("active_release: %w", err)
	}
	if released == 0 {
		return fmt.Errorf("finish job %d: %w", j.SystemID, plugin.ErrLeaseLost)
	}
	if _, err := sess.Exec(queryJobCancelingUpdate, j.Error, attributesJSON(j), j.SystemID); err != nil {
		return fmt.Errorf("canceling_update: %w", err)
	}
	return nil

}

// lockJob locks a job's row until the session's transaction ends. Every change of a job's holder
// (Claim, the janitor's claim and release) is made while that row is locked, so once lockJob
// returns, the session's later statements see the job's current holder. Without it, a statement
// that waited on the row reads the holder from before the wait and acts on a claim that is gone.
// Take it before touching active_jobs: the janitor locks jobs first too, so the two can't deadlock.
func lockJob(sess *Session, systemJobID int64) error {

	if _, err := sess.Exec(queryJobLock, systemJobID); err != nil {
		return fmt.Errorf("lock job %d: %w", systemJobID, err)
	}

	return nil

}

func (s *jobStore) Keepalive(ctx context.Context, systemJobID int64, agent string) error {

	sess, err := s.db.NewSessionContext(ctx, false)
	if err != nil {
		return err
	}
	defer sess.Close()

	_, err = sess.Exec(queryActiveJobKeepalive, systemJobID, agent)
	return err

}

// attributesJSON is j's attributes for the status update: empty keeps the ones already stored.
func attributesJSON(j *job.Job) string {
	if len(j.JobAttributes) == 0 {
		return ``
	}
	data, err := json.Marshal(j.JobAttributes)
	if err != nil {
		return ``
	}
	return string(data)
}
