package janitor

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	jobStatus "github.com/patterninc/heimdall/pkg/object/job/status"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// captureLog runs fn with the default logger writing to a buffer and returns what was logged.
// Tests in this package don't run in parallel, so swapping the default is safe.
func captureLog(t *testing.T, fn func()) string {
	t.Helper()
	var buf bytes.Buffer
	orig := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(orig)
	fn()
	return buf.String()
}

// The store keeps no cleanup errors, so the log is the only record of why a job's Cleanup failed,
// and of a job ended without it: each names the job and the attempt.
func TestCleanupFailuresAreLogged(t *testing.T) {

	failing := candidate(1, `failing`, jobStatus.Running, true, 1) // claimed: its attempt 2
	ended := candidate(2, `plain`, jobStatus.Canceling, true, 3)   // out of attempts
	failing.Job.ID, ended.Job.ID = `job-failing`, `job-ended`
	j := &Janitor{
		jobs: &fakeJobs{candidates: []plugin.CleanupCandidate{failing, ended}}, agentName: thisJanitor, CleanupAttempts: 3,
		commandHandlers: map[string]plugin.Handler{`failing`: failingCleanup{}, `plain`: handler{}},
	}

	out := captureLog(t, func() { j.worker() })

	for _, want := range []string{
		`msg="cleanup failed" job_id=job-failing attempt=2 error="cleanup_handler: cleanup failed"`,
		`msg="cleanup failed too many times: ending the job without it" job_id=job-ended attempts=3`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("log has no %q:\n%s", want, out)
		}
	}

}
