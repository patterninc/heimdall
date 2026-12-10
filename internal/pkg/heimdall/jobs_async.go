package heimdall

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/patterninc/heimdall/pkg/object/job"
	"github.com/patterninc/heimdall/pkg/object/job/status"
	"github.com/patterninc/heimdall/pkg/plugin"
)

const (
	formatErrUnknownCommand = "unknown command: %s"
	formatErrUnknownCluster = "unknown cluster: %s"
)

var (
	telemetryHeimdallRunAsyncJob = telemetryPackage.Method(`heimdallRunAsyncJob`)
)

// getAsyncJobs claims up to limit queued jobs for this agent.
func (h *Heimdall) getAsyncJobs(limit int) ([]*job.Job, error) {
	return h.Store.Jobs.Claim(context.Background(), h.agentName, limit)
}

func (h *Heimdall) runAsyncJob(ctx context.Context, j *job.Job) error {

	// Track DB connection for async job execution
	defer telemetryHeimdallRunAsyncJob.Latency(time.Now())

	// a job claimed while already running was released by the janitor, so we reattach to it
	resume := j.Status == status.Running

	// let's update job status that we're running it...
	err := h.Store.Jobs.SetRunning(ctx, h.agentName, j)
	if errors.Is(err, plugin.ErrLeaseLost) {
		// we stalled long enough to lose our claim: the job is its new holder's to run and finish
		return nil
	}
	if errors.Is(err, plugin.ErrJobNotRunnable) {
		// canceled or ended since we claimed it: don't run it. As CANCELING it stays queued for the
		// janitor to clean up; one the janitor already ended keeps its status
		j.Status = status.Canceling
		return h.updateAsyncJobStatus(j, nil)
	} else if err != nil {
		telemetryHeimdallRunAsyncJob.Error("set_running")
		return h.updateAsyncJobStatus(j, failJob(j, err))
	}

	// do we have the command?
	command, found := h.Commands[j.CommandID]
	if !found {
		telemetryHeimdallRunAsyncJob.Error("unknown_command")
		return h.updateAsyncJobStatus(j, failJob(j, fmt.Errorf(formatErrUnknownCommand, j.CommandID)))
	}

	// do we have hte cluster?
	cluster, found := h.Clusters[j.ClusterID]
	if !found {
		telemetryHeimdallRunAsyncJob.Error("unknown_cluster")
		return h.updateAsyncJobStatus(j, failJob(j, fmt.Errorf(formatErrUnknownCluster, j.ClusterID)))
	}

	telemetryHeimdallRunAsyncJob.Success()

	return h.updateAsyncJobStatus(j, h.runJob(ctx, j, command, cluster, resume))

}

// failJob marks a job that couldn't run as FAILED, with err as the reason, and returns err. A job
// taken off the queue (Finish) must end in a final status: nothing picks it up again.
func failJob(j *job.Job, err error) error {
	j.Status = status.Failed
	j.Error = err.Error()
	return err
}

// updateAsyncJobStatus records the job's outcome and takes it off the queue. It returns the job's
// own error: a failure to record it is only logged. When this agent has lost the job (the janitor
// took it, or released it to another agent), its new holder decides the outcome.
func (h *Heimdall) updateAsyncJobStatus(j *job.Job, jobError error) error {

	err := h.Store.Jobs.Finish(context.Background(), h.agentName, j)
	switch {
	case errors.Is(err, plugin.ErrLeaseLost):
		slog.Warn(`job outcome not recorded: this agent no longer holds the job`, `job_id`, j.ID)
	case err != nil:
		// TODO: implement proper logging
		fmt.Println(`job status update error:`, err)
	}

	return jobError

}
