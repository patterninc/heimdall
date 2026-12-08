package heimdall

import (
	"context"
	"fmt"
	"time"

	"github.com/hladush/go-telemetry/pkg/telemetry"
	"github.com/patterninc/heimdall/pkg/object/job"
	"github.com/patterninc/heimdall/pkg/object/job/status"
)

const (
	formatErrUnknownCommand = "unknown command: %s"
	formatErrUnknownCluster = "unknown cluster: %s"
)

var (
	runAsyncJobMethod = telemetry.NewMethod("db_connection", "run_async_job")
)

// getAsyncJobs claims up to limit queued jobs for this agent.
func (h *Heimdall) getAsyncJobs(limit int) ([]*job.Job, error) {
	return h.store.Jobs.Claim(context.Background(), h.agentName, limit)
}

func (h *Heimdall) runAsyncJob(ctx context.Context, j *job.Job) error {

	// Track DB connection for async job execution
	defer runAsyncJobMethod.RecordLatency(time.Now())
	runAsyncJobMethod.CountRequest()

	// a job claimed while already running was released by the janitor, so we reattach to it
	resume := j.Status == status.Running

	// let's update job status that we're running it...
	if err := h.store.Jobs.SetRunning(ctx, j); err != nil {
		runAsyncJobMethod.LogAndCountError(err, "set_running")
		return h.updateAsyncJobStatus(j, err)
	}

	// do we have the command?
	command, found := h.Commands[j.CommandID]
	if !found {
		return h.updateAsyncJobStatus(j, fmt.Errorf(formatErrUnknownCommand, j.CommandID))
	}

	// do we have hte cluster?
	cluster, found := h.Clusters[j.ClusterID]
	if !found {
		return h.updateAsyncJobStatus(j, fmt.Errorf(formatErrUnknownCluster, j.ClusterID))
	}

	runAsyncJobMethod.CountSuccess()
	return h.updateAsyncJobStatus(j, h.runJob(ctx, j, command, cluster, resume))

}

// updateAsyncJobStatus records the job's outcome and takes it off the queue. It returns the job's
// own error: a failure to record it is only logged.
func (h *Heimdall) updateAsyncJobStatus(j *job.Job, jobError error) error {

	if err := h.store.Jobs.Finish(context.Background(), j); err != nil {
		// TODO: implement proper logging
		fmt.Println(`job status update error:`, err)
	}

	return jobError

}
