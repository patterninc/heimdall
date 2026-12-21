package janitor

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"sync"
	"time"

	"github.com/go-faster/errors"
	"github.com/hladush/go-telemetry/pkg/telemetry"
	"github.com/patterninc/heimdall/internal/pkg/database"
	"github.com/patterninc/heimdall/pkg/object/job"
	jobStatus "github.com/patterninc/heimdall/pkg/object/job/status"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// routine types: which routine owns a job's active_jobs row (ids of the routine_types table)
const (
	routineRun     = 1 // RUN: an agent runs the job
	routineCleanup = 2 // CLEANUP: the janitor stops the job's remote work before ending it
)

var (
	cleanupJobsMethod = telemetry.NewMethod("cleanup_jobs", "janitor")
	workerMethod      = telemetry.NewMethod("worker", "janitor")
)

//go:embed queries/stale_and_canceling_jobs_select.sql
var queryStaleAndCancelingJobsSelect string

//go:embed queries/active_jobs_release.sql
var queryActiveJobsRelease string

//go:embed queries/active_jobs_claim.sql
var queryActiveJobsClaim string

//go:embed queries/active_jobs_heartbeat.sql
var queryActiveJobsHeartbeat string

//go:embed queries/active_jobs_delete.sql
var queryActiveJobsDelete string

//go:embed queries/jobs_set_canceled.sql
var queryJobsSetCanceled string

//go:embed queries/jobs_set_failed.sql
var queryJobsSetFailed string

// reapJob is a stale or canceling job the janitor picked, with the state of its active_jobs row.
type reapJob struct {
	*job.Job
	awol     bool // no heartbeat for awol_timeout
	routine  int  // routineRun or routineCleanup
	attempts int  // cleanup attempts so far
}

// worker reaps one batch of jobs in three steps, so no transaction is open while plugins clean up:
// claim (short transaction), Cleanup with a deadline while heartbeating the claims, and finalize
// (short transaction) for the jobs whose Cleanup succeeded. A failed Cleanup leaves its claim to
// go stale, and the job is claimed again after stale_job. It returns whether it found any jobs.
func (j *Janitor) worker() bool {

	workerMethod.CountRequest()
	defer workerMethod.RecordLatency(time.Now())

	claimed, found, err := j.claimInSession()
	if err != nil {
		workerMethod.LogAndCountError(err, "claim")
		return false
	}
	if !found {
		workerMethod.CountSuccess("no_jobs")
		return false
	}

	stopHeartbeat := j.heartbeat(claimed)
	cleaned := j.cleanupAll(claimed)
	stopHeartbeat()

	if err := j.finalizeInSession(cleaned); err != nil {
		workerMethod.LogAndCountError(err, "finalize")
		return true
	}

	workerMethod.CountSuccess()
	return true

}

func (j *Janitor) claimInSession() (claimed []*reapJob, found bool, err error) {

	sess, err := j.db.NewSession(true)
	if err != nil {
		return nil, false, errors.Wrap(err, "new_session")
	}
	defer sess.Close()

	if claimed, found, err = j.claim(sess); err != nil {
		return nil, false, err
	}
	if err := sess.Commit(); err != nil {
		return nil, false, errors.Wrap(err, "commit")
	}

	return claimed, found, nil

}

func (j *Janitor) finalizeInSession(jobs []*reapJob) error {

	if len(jobs) == 0 {
		return nil
	}

	sess, err := j.db.NewSession(true)
	if err != nil {
		return errors.Wrap(err, "new_session")
	}
	defer sess.Close()

	if err := j.finalize(sess, jobs); err != nil {
		return err
	}
	if err := sess.Commit(); err != nil {
		return errors.Wrap(err, "commit")
	}

	return nil

}

// claim picks a batch of stale and canceling jobs and decides each one: a resumable job is
// released to another agent; a job out of cleanup attempts is ended without calling Cleanup;
// every other job is claimed for cleanup and returned. A job that another janitor or an agent
// claimed after it was picked is skipped. found says whether the batch had any jobs.
func (j *Janitor) claim(sess *database.Session) (claimed []*reapJob, found bool, err error) {

	jobs, err := j.queryJobs(sess)
	if err != nil {
		return nil, false, err
	}
	if len(jobs) == 0 {
		return nil, false, nil
	}

	rest, resumable := j.splitResumable(jobs)
	for _, jb := range resumable {
		if _, err := sess.Exec(queryActiveJobsRelease, jb.SystemID); err != nil {
			return nil, true, errors.Wrap(err, "release")
		}
	}

	var outOfAttempts []*reapJob
	for _, jb := range rest {
		row, err := sess.QueryRow(queryActiveJobsClaim, jb.SystemID, j.agentName, j.StaleJob)
		if err != nil {
			return nil, true, errors.Wrap(err, "claim")
		}
		if err := row.Scan(&jb.attempts); errors.Is(err, sql.ErrNoRows) {
			// another janitor or an agent took the job after we picked it: it's theirs
			continue
		} else if err != nil {
			return nil, true, errors.Wrap(err, "claim")
		}
		if jb.attempts > j.cleanupAttempts() {
			outOfAttempts = append(outOfAttempts, jb)
			continue
		}
		claimed = append(claimed, jb)
	}

	for _, jb := range outOfAttempts {
		cleanupJobsMethod.LogAndCountError(fmt.Errorf("job %s: Cleanup failed %d times, ending the job without it", jb.ID, j.cleanupAttempts()), "out_of_attempts", jb.CommandName, jb.ClusterName)
	}
	if err := j.finalize(sess, outOfAttempts); err != nil {
		return nil, true, err
	}

	return claimed, true, nil

}

func (j *Janitor) queryJobs(sess *database.Session) ([]*reapJob, error) {

	rows, err := sess.Query(queryStaleAndCancelingJobsSelect, j.StaleJob, defaultJobLimit, j.AWOLTimeout)
	if err != nil {
		return nil, errors.Wrap(err, "query_stale_and_canceling_jobs_select")
	}
	defer rows.Close()

	jobs := make([]*reapJob, 0)
	for rows.Next() {
		jb := &reapJob{Job: &job.Job{}}
		if err := rows.Scan(&jb.SystemID, &jb.ID, &jb.Status, &jb.CommandID, &jb.ClusterID, &jb.awol, &jb.routine, &jb.attempts); err != nil {
			return nil, errors.Wrap(err, "scan")
		}
		jobs = append(jobs, jb)
	}

	if err := rows.Err(); err != nil {
		return nil, errors.Wrap(err, "rows")
	}

	return jobs, nil

}

// splitResumable separates the jobs another agent can resume from the rest: accepted and running
// jobs that an agent was running (not the janitor cleaning up), whose plugin implements
// plugin.Resumer, and that haven't been without a heartbeat for awol_timeout.
func (j *Janitor) splitResumable(jobs []*reapJob) (rest, resumable []*reapJob) {

	for _, jb := range jobs {
		_, isResumer := j.commandHandlers[jb.CommandID].(plugin.Resumer)
		if isResumer && jb.routine == routineRun && (jb.Status == jobStatus.Accepted || jb.Status == jobStatus.Running) && !jb.awol {
			resumable = append(resumable, jb)
		} else {
			rest = append(rest, jb)
		}
	}

	return rest, resumable

}

// heartbeat keeps the janitor's claims fresh while their Cleanup runs, so no other janitor takes
// them over. A claim another janitor has taken over since is left alone. The returned function
// stops it.
func (j *Janitor) heartbeat(jobs []*reapJob) (stop func()) {

	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)

	go func() {
		defer wg.Done()

		ticker := time.NewTicker(j.KeepaliveInterval())
		defer ticker.Stop()

		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				j.heartbeatOnce(jobs)
			}
		}
	}()

	return func() {
		close(done)
		wg.Wait()
	}

}

func (j *Janitor) heartbeatOnce(jobs []*reapJob) {

	sess, err := j.db.NewSession(false)
	if err != nil {
		workerMethod.LogAndCountError(err, "heartbeat")
		return
	}
	defer sess.Close()

	for _, jb := range jobs {
		if _, err := sess.Exec(queryActiveJobsHeartbeat, jb.SystemID, j.agentName); err != nil {
			workerMethod.LogAndCountError(err, "heartbeat")
		}
	}

}

// cleanupAll runs Cleanup for every job in parallel and returns the jobs it succeeded for.
func (j *Janitor) cleanupAll(jobs []*reapJob) []*reapJob {

	ok := make([]bool, len(jobs))
	var wg sync.WaitGroup
	for i, jb := range jobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := j.cleanup(jb.Job); err != nil {
				cleanupJobsMethod.LogAndCountError(fmt.Errorf("job %s, attempt %d: %w", jb.ID, jb.attempts, err), "cleanup", jb.CommandName, jb.ClusterName)
				return
			}
			ok[i] = true
		}()
	}
	wg.Wait()

	cleaned := make([]*reapJob, 0, len(jobs))
	for i, jb := range jobs {
		if ok[i] {
			cleaned = append(cleaned, jb)
		}
	}

	return cleaned

}

// cleanup calls the Cleanup method of the job's command plugin and waits for it until its deadline.
// A plugin that ignores the deadline is left running: its late result is dropped, and the attempt
// counts as failed, so the claim goes stale and the job is claimed again. That's safe because
// Cleanup must be idempotent.
func (j *Janitor) cleanup(jb *job.Job) error {

	cleanupJobsMethod.CountRequest(jb.CommandName, jb.ClusterName)

	handler := j.commandHandlers[jb.CommandID]
	if handler == nil {
		cleanupJobsMethod.CountRequest("no_cleanup_handler", jb.CommandName, jb.ClusterName)
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), j.cleanupTimeout())
	defer cancel()

	done := make(chan error, 1) // buffered: a plugin that returns after we stopped waiting doesn't block
	go func() { done <- handler.Cleanup(ctx, jb.ID, j.clusters[jb.ClusterID]) }()

	var err error
	select {
	case err = <-done:
	case <-ctx.Done():
		err = ctx.Err()
	}
	if err != nil {
		cleanupJobsMethod.CountError("cleanup_handler", jb.CommandName, jb.ClusterName)
		return errors.Wrap(err, "cleanup_handler")
	}

	return nil

}

// finalize ends the jobs the janitor still holds for cleanup: a canceling job is canceled, an
// accepted or running one is failed, and the claim is removed. A job whose agent finished it, or
// whose claim another janitor took over, is left alone.
func (j *Janitor) finalize(sess *database.Session, jobs []*reapJob) error {

	for _, jb := range jobs {
		for _, q := range []string{queryJobsSetCanceled, queryJobsSetFailed, queryActiveJobsDelete} {
			if _, err := sess.Exec(q, jb.SystemID, j.agentName); err != nil {
				return errors.Wrapf(err, "finalize job %s", jb.ID)
			}
		}
	}

	return nil

}
