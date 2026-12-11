package janitor

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/babourine/x/pkg/telemetry"
	"github.com/go-faster/errors"

	"github.com/patterninc/heimdall/pkg/object/job"
	jobStatus "github.com/patterninc/heimdall/pkg/object/job/status"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// cleanup durations, in the telemetry package's unit (microseconds)
const (
	telemetrySecond = 1e6
	telemetryMinute = 60 * telemetrySecond
)

// cleanupDurationBuckets spans a Cleanup that ends in milliseconds to one cut off by a long
// cleanup_timeout (default 300s): a longer one lands in +Inf.
var cleanupDurationBuckets = []float64{
	// under a second
	0.1 * telemetrySecond, 0.25 * telemetrySecond, 0.5 * telemetrySecond,
	// every second up to 10s
	1 * telemetrySecond, 2 * telemetrySecond, 3 * telemetrySecond, 4 * telemetrySecond, 5 * telemetrySecond,
	6 * telemetrySecond, 7 * telemetrySecond, 8 * telemetrySecond, 9 * telemetrySecond, 10 * telemetrySecond,
	// every 10s up to a minute
	20 * telemetrySecond, 30 * telemetrySecond, 40 * telemetrySecond, 50 * telemetrySecond,
	// every minute up to 10m
	1 * telemetryMinute, 2 * telemetryMinute, 3 * telemetryMinute, 4 * telemetryMinute, 5 * telemetryMinute,
	6 * telemetryMinute, 7 * telemetryMinute, 8 * telemetryMinute, 9 * telemetryMinute, 10 * telemetryMinute,
}

var (
	telemetryJanitorWorker  = telemetryPackage.Method(`janitorWorker`)
	telemetryJanitorCleanup = telemetryPackage.Method(`janitorCleanup`,
		telemetry.WithName(`job_cleanup`),
		telemetry.WithLabels([]string{`command`, `cluster`}),
		telemetry.WithBuckets(cleanupDurationBuckets))
)

// worker reaps one batch of jobs in three steps, so nothing is held in the store while plugins
// clean up: claim (one atomic store call), Cleanup with a deadline while heartbeating the claims,
// and finalize (one atomic store call) for the jobs whose Cleanup succeeded. A failed Cleanup
// leaves its claim to go stale, and the job is claimed again after stale_job. It returns whether
// it found any jobs.
func (j *Janitor) worker() bool {

	defer telemetryJanitorWorker.Latency(time.Now())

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
		telemetryJanitorWorker.Error("claim")
		return false
	}
	if !claims.Found {
		telemetryJanitorWorker.Success("no_jobs")

		return false
	}

	for _, jb := range claims.Ended {
		telemetryJanitorCleanup.With(jb.CommandName, jb.ClusterName).Error("out_of_attempts")
		slog.Warn(`cleanup failed too many times: ending the job without it`, `job_id`, jb.ID, `attempts`, j.cleanupAttempts())
	}

	stopHeartbeat := j.heartbeat(systemIDs(claims.Claimed))
	cleaned := j.cleanupAll(claims.Claimed, attempts)
	stopHeartbeat()

	if err := j.jobs.FinalizeCleanup(ctx, j.agentName, systemIDs(cleaned)); err != nil {
		telemetryJanitorWorker.Error("finalize")
		return true
	}

	telemetryJanitorWorker.Success()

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
					telemetryJanitorWorker.Error("heartbeat")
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
				// the store keeps no cleanup errors: this line is the only record of why
				slog.Warn(`cleanup failed`, `job_id`, jb.ID, `attempt`, attempts[jb.SystemID], `error`, err.Error())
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

	r := telemetryJanitorCleanup.With(jb.CommandName, jb.ClusterName)
	defer r.Latency(time.Now())

	handler := j.commandHandlers[jb.CommandID]
	if handler == nil {
		r.Success("no_cleanup_handler")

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
		if ctx.Err() != nil {
			r.Error("timeout")
		} else {
			r.Error("plugin")
		}
		return errors.Wrap(err, "cleanup_handler")
	}

	r.Success()

	return nil

}

func systemIDs(jobs []*job.Job) []int64 {
	ids := make([]int64, len(jobs))
	for i, jb := range jobs {
		ids[i] = jb.SystemID
	}
	return ids
}
