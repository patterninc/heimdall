package janitor

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/go-faster/errors"
	"github.com/hladush/go-telemetry/pkg/telemetry"
	"github.com/patterninc/heimdall/pkg/object/job"
	jobStatus "github.com/patterninc/heimdall/pkg/object/job/status"
	"github.com/patterninc/heimdall/pkg/plugin"
)

var (
	cleanupJobsMethod = telemetry.NewMethod("cleanup_jobs", "janitor")
	workerMethod      = telemetry.NewMethod("worker", "janitor")
)

// worker reaps one batch of jobs in three steps, so nothing is held in the store while plugins
// clean up: claim (one atomic store call), Cleanup with a deadline while heartbeating the claims,
// and finalize (one atomic store call) for the jobs whose Cleanup succeeded. A failed Cleanup
// leaves its claim to go stale, and the job is claimed again after stale_job. It returns whether
// it found any jobs.
func (j *Janitor) worker() bool {

	workerMethod.CountRequest()
	defer workerMethod.RecordLatency(time.Now())

	ctx := context.Background()

	// attempt numbers of the claimed jobs, for the logs
	attempts := map[int64]int{}
	claims, err := j.jobs.ClaimForCleanup(ctx, plugin.CleanupRequest{
		Agent:      j.agentName,
		Limit:      defaultJobLimit,
		StaleAfter: time.Duration(j.StaleJob) * time.Second,
		AWOLAfter:  time.Duration(j.AWOLTimeout) * time.Second,
		Decide: func(c plugin.CleanupCandidate) plugin.CleanupDecision {
			d := j.decide(c)
			if d == plugin.Claim {
				attempts[c.Job.SystemID] = attempt(c)
			}
			return d
		},
	})
	if err != nil {
		workerMethod.LogAndCountError(err, "claim")
		return false
	}
	if !claims.Found {
		workerMethod.CountSuccess("no_jobs")
		return false
	}

	for _, jb := range claims.Ended {
		cleanupJobsMethod.LogAndCountError(fmt.Errorf("job %s: Cleanup failed %d times, ending the job without it", jb.ID, j.cleanupAttempts()), "out_of_attempts", jb.CommandName, jb.ClusterName)
	}

	stopHeartbeat := j.heartbeat(systemIDs(claims.Claimed))
	cleaned := j.cleanupAll(claims.Claimed, attempts)
	stopHeartbeat()

	if err := j.jobs.FinalizeCleanup(ctx, j.agentName, systemIDs(cleaned)); err != nil {
		workerMethod.LogAndCountError(err, "finalize")
		return true
	}

	workerMethod.CountSuccess()
	return true

}

// decide is the janitor's policy for a job it may reap:
//   - an accepted or running job that an agent was running (not one in cleanup), whose plugin
//     implements plugin.Resumer, and that hasn't been quiet for awol_timeout, is released for
//     another agent to resume;
//   - a job whose Cleanup has failed cleanup_attempts times is ended without calling it again;
//   - every other job is claimed for cleanup.
func (j *Janitor) decide(c plugin.CleanupCandidate) plugin.CleanupDecision {

	_, isResumer := j.commandHandlers[c.Job.CommandID].(plugin.Resumer)
	running := c.Job.Status == jobStatus.Accepted || c.Job.Status == jobStatus.Running
	if isResumer && !c.Cleaning && running && !c.AWOL {
		return plugin.Release
	}

	if attempt(c) > j.cleanupAttempts() {
		return plugin.End
	}

	return plugin.Claim

}

// attempt is the number of the cleanup attempt that claiming c would start.
func attempt(c plugin.CleanupCandidate) int {
	if c.Cleaning {
		return c.Attempts + 1
	}
	return 1
}

// heartbeat keeps the janitor's claims fresh while their Cleanup runs, so no other janitor takes
// them over. A claim another janitor has taken over since is left alone. The returned function
// stops it.
func (j *Janitor) heartbeat(systemJobIDs []int64) (stop func()) {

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
				if err := j.jobs.HeartbeatCleanup(context.Background(), j.agentName, systemJobIDs); err != nil {
					workerMethod.LogAndCountError(err, "heartbeat")
				}
			}
		}
	}()

	return func() {
		close(done)
		wg.Wait()
	}

}

// cleanupAll runs Cleanup for every job in parallel and returns the jobs it succeeded for.
func (j *Janitor) cleanupAll(jobs []*job.Job, attempts map[int64]int) []*job.Job {

	ok := make([]bool, len(jobs))
	var wg sync.WaitGroup
	for i, jb := range jobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := j.cleanup(jb); err != nil {
				cleanupJobsMethod.LogAndCountError(fmt.Errorf("job %s, attempt %d: %w", jb.ID, attempts[jb.SystemID], err), "cleanup", jb.CommandName, jb.ClusterName)
				return
			}
			ok[i] = true
		}()
	}
	wg.Wait()

	cleaned := make([]*job.Job, 0, len(jobs))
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

func systemIDs(jobs []*job.Job) []int64 {
	ids := make([]int64, len(jobs))
	for i, jb := range jobs {
		ids[i] = jb.SystemID
	}
	return ids
}
