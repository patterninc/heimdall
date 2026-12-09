package janitor

import (
	"math"
	"reflect"
	"testing"

	jobStatus "github.com/patterninc/heimdall/pkg/object/job/status"
	"github.com/patterninc/heimdall/pkg/plugin"
	"github.com/patterninc/heimdall/test/pkg/telemetrytest"
)

const (
	cleanupDuration = `heimdall_job_cleanup_duration_microseconds`
	cleanupSuccess  = `heimdall_job_cleanup_counter_success_total`
	cleanupErrors   = `heimdall_job_cleanup_counter_errors_total`
	workerSuccess   = `heimdall_method_counter_success_total`
)

var inf = math.Inf(1) // the last bucket of every histogram

// Every Cleanup is timed and counted per command and cluster, with its outcome: a success (tagged
// when there was nothing to clean up), or an error marked with what failed.
func TestCleanupTelemetry(t *testing.T) {

	telemetrytest.Start(t)

	tests := []struct {
		name    string
		handler plugin.Handler // nil: the command has no plugin
		timeout int
		metric  string
		labels  []string
	}{
		{`cleaned`, handler{}, 0, cleanupSuccess, []string{`tag`, `ok`}},
		{`no plugin`, nil, 0, cleanupSuccess, []string{`tag`, `no_cleanup_handler`}},
		{`plugin fails`, failingCleanup{}, 0, cleanupErrors, []string{`error`, `plugin`}},
		{`cut off`, hangingCleanup{}, 1, cleanupErrors, []string{`error`, `timeout`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			command, cluster := `cleanup `+tt.name, `cluster `+tt.name // a series of its own
			j := &Janitor{CleanupTimeout: tt.timeout, commandHandlers: map[string]plugin.Handler{}}
			if tt.handler != nil {
				j.commandHandlers[`cmd`] = tt.handler
			}
			jb := cleanupJob(`cmd`)
			jb.CommandName, jb.ClusterName = command, cluster

			j.cleanup(jb)

			series := []string{`command`, command, `cluster`, cluster}
			if got := telemetrytest.Value(t, tt.metric, append(series, tt.labels...)...); got != 1 {
				t.Errorf("%s%v = %v, want 1", tt.metric, tt.labels, got)
			}
			if got := telemetrytest.Value(t, cleanupDuration+`_count`, series...); got != 1 {
				t.Errorf("%s_count = %v, want 1", cleanupDuration, got)
			}
			want := append(append([]float64{}, cleanupDurationBuckets...), inf)
			if got := telemetrytest.Buckets(t, cleanupDuration, series...); !reflect.DeepEqual(got, want) {
				t.Errorf("buckets %v, want %v", got, want)
			}
		})
	}

}

// A job ended without its Cleanup, out of attempts, is counted as a cleanup error of its command.
func TestWorkerCountsJobsOutOfAttempts(t *testing.T) {

	telemetrytest.Start(t)

	ended := candidate(1, `plain`, jobStatus.Canceling, true, 3)
	ended.Job.CommandName, ended.Job.ClusterName = `out of attempts`, `cluster out of attempts`
	j := &Janitor{jobs: &fakeJobs{candidates: []plugin.CleanupCandidate{ended}}, agentName: thisJanitor, CleanupAttempts: 3}

	j.worker()

	labels := []string{`command`, `out of attempts`, `cluster`, `cluster out of attempts`, `error`, `out_of_attempts`}
	if got := telemetrytest.Value(t, cleanupErrors, labels...); got != 1 {
		t.Errorf("%s%v = %v, want 1", cleanupErrors, labels, got)
	}

}

// An empty batch is a success tagged no_jobs, so idle polls don't read as work done.
func TestWorkerCountsEmptyBatches(t *testing.T) {

	telemetrytest.Start(t)
	labels := []string{`method`, `janitorWorker`, `tag`, `no_jobs`}
	before := telemetrytest.Value(t, workerSuccess, labels...)

	(&Janitor{jobs: &fakeJobs{}, agentName: thisJanitor}).worker()

	if got := telemetrytest.Value(t, workerSuccess, labels...) - before; got != 1 {
		t.Errorf("%s%v went up by %v, want 1", workerSuccess, labels, got)
	}

}
