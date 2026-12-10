package heimdall

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/babourine/x/pkg/build"

	"github.com/patterninc/heimdall/internal/pkg/janitor"
	"github.com/patterninc/heimdall/pkg/object"
	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/command"
	"github.com/patterninc/heimdall/pkg/object/job"
	jobStatus "github.com/patterninc/heimdall/pkg/object/job/status"
	"github.com/patterninc/heimdall/pkg/object/status"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// TestGetAsyncJobs claims jobs under this agent's name, as many as the pool asks for.
func TestGetAsyncJobs(t *testing.T) {

	h, jobs := newFakeJobs()
	h.agentName = `agent-1`
	jobs.claimed = []*job.Job{{Object: object.Object{ID: `j1`}}}

	got, err := h.getAsyncJobs(7)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, jobs.claimed) {
		t.Errorf("got %v, want the claimed jobs", got)
	}
	if jobs.claim.agent != `agent-1` || jobs.claim.limit != 7 {
		t.Errorf("claimed for %q, limit %d; want agent-1, 7", jobs.claim.agent, jobs.claim.limit)
	}

}

// TestRunAsyncJobEndsOnEveryPath: whatever stops an async job before it runs, heimdall still asks
// the store to finish it, so it leaves the queue, and returns the reason.
func TestRunAsyncJobEndsOnEveryPath(t *testing.T) {

	storeErr := errors.New(`store down`)

	tests := []struct {
		name      string
		commandID string
		runErr    error
		wantCalls []string
		wantErr   string
	}{
		{`SetRunning fails`, `c1`, storeErr, []string{`SetRunning`, `Finish`}, `store down`},
		{`unknown command`, `nope`, nil, []string{`SetRunning`, `Finish`}, `unknown command: nope`},
		{`unknown cluster`, `c1`, nil, []string{`SetRunning`, `Finish`}, `unknown cluster: cl1`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, jobs := newFakeJobs()
			h.agentName = `agent-1`
			jobs.runErr = tt.runErr
			h.Commands = command.Commands{`c1`: newCommand(`c1`, status.Active, `alice`, `shell`)}
			j := &job.Job{Object: object.Object{ID: `j1`}, CommandID: tt.commandID, ClusterID: `cl1`}

			err := h.runAsyncJob(context.Background(), j)
			if err == nil || err.Error() != tt.wantErr {
				t.Errorf("error %v, want %q", err, tt.wantErr)
			}
			if !reflect.DeepEqual(jobs.calls, tt.wantCalls) {
				t.Errorf("store calls %v, want %v", jobs.calls, tt.wantCalls)
			}
			// Finish takes the job off the queue for good, so it must end FAILED: left ACCEPTED or
			// RUNNING, nothing would ever pick it up again
			if f := jobs.finished; f == nil || f.Status != jobStatus.Failed || f.Error != tt.wantErr {
				t.Errorf("finished %+v, want FAILED with error %q", f, tt.wantErr)
			}
			if jobs.finishAgent != `agent-1` {
				t.Errorf("finished for agent %q, want agent-1: the store checks the agent still holds the job", jobs.finishAgent)
			}
		})
	}

}

// TestRunAsyncJobNotRunnable: a job canceled or ended after it was claimed isn't run. The agent
// finishes it as CANCELING: the store keeps a canceled job queued for the janitor to clean up, and
// leaves one the janitor already ended alone.
func TestRunAsyncJobNotRunnable(t *testing.T) {

	h, jobs := newFakeJobs()
	jobs.runErr = fmt.Errorf("set running: %w", plugin.ErrJobNotRunnable)
	h.Commands = command.Commands{`c1`: newCommand(`c1`, status.Active, `alice`, `shell`)}
	j := &job.Job{Object: object.Object{ID: `j1`}, CommandID: `c1`, ClusterID: `cl1`, Status: jobStatus.Accepted}

	if err := h.runAsyncJob(context.Background(), j); err != nil {
		t.Errorf("error %v, want none: nothing went wrong", err)
	}
	if want := []string{`SetRunning`, `Finish`}; !reflect.DeepEqual(jobs.calls, want) {
		t.Errorf("store calls %v, want %v", jobs.calls, want)
	}
	if f := jobs.finished; f == nil || f.Status != jobStatus.Canceling {
		t.Errorf("finished %+v, want CANCELING", f)
	}

}

// An agent that lost its claim before starting the job (the janitor took it, or released it to
// another agent) neither runs it nor finishes it: the job's outcome belongs to its new holder.
func TestRunAsyncJobLeaseLost(t *testing.T) {

	h, jobs := newFakeJobs()
	h.agentName = `agent-1`
	jobs.runErr = fmt.Errorf("set job 1 running: %w", plugin.ErrLeaseLost)
	h.Commands = command.Commands{`c1`: newCommand(`c1`, status.Active, `alice`, `shell`)}
	j := &job.Job{Object: object.Object{ID: `j1`}, CommandID: `c1`, ClusterID: `cl1`, Status: jobStatus.Accepted}

	if err := h.runAsyncJob(context.Background(), j); err != nil {
		t.Errorf("error %v, want none: the job is someone else's now", err)
	}
	if want := []string{`SetRunning`}; !reflect.DeepEqual(jobs.calls, want) {
		t.Errorf("store calls %v, want %v: no Finish", jobs.calls, want)
	}
	if jobs.runAgent != `agent-1` {
		t.Errorf("SetRunning for agent %q, want agent-1", jobs.runAgent)
	}

}

// A job whose runtime can't be set up fails, with the reason, instead of keeping the status it had:
// an async job is taken off the queue after runJob, and a sync job is recorded.
func TestRunJobFailsWhenItCantStart(t *testing.T) {

	dir := t.TempDir()
	notADir := filepath.Join(dir, `file`)
	if err := os.WriteFile(notADir, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	h, _ := newFakeJobs()
	h.Build = &build.Build{}
	h.JobsDirectory = filepath.Join(dir, `jobs`)
	h.ArchiveDirectory = filepath.Join(dir, `archive`)
	h.ResultDirectory = notADir // creating the result directory fails
	j := &job.Job{Object: object.Object{ID: `j1`}, Status: jobStatus.Running}

	err := h.runJob(context.Background(), j, newCommand(`c1`, status.Active, `alice`, `shell`), &cluster.Cluster{}, false)
	if err == nil {
		t.Fatal("runJob succeeded with no result directory")
	}
	if j.Status != jobStatus.Failed || j.Error != err.Error() {
		t.Errorf("job ended %v with error %q, want FAILED with %q", j.Status, j.Error, err)
	}

	// runtime.Close archives the working directory in the background, then removes it: wait, so
	// it doesn't outlive the test
	waitUntil(t, func() bool {
		_, err := os.Stat(filepath.Join(h.JobsDirectory, j.ID))
		return os.IsNotExist(err)
	})

}

// TestUpdateAsyncJobStatus records the job as it ended and returns the job's own error, even when
// the store can't record it.
func TestUpdateAsyncJobStatus(t *testing.T) {

	jobErr := errors.New(`plugin failed`)

	for _, finishErr := range []error{nil, errors.New(`store down`)} {
		h, jobs := newFakeJobs()
		jobs.finishErr = finishErr
		j := &job.Job{Object: object.Object{ID: `j1`}, Status: jobStatus.Failed, Error: `plugin failed`}

		if err := h.updateAsyncJobStatus(j, jobErr); err != jobErr {
			t.Errorf("finish error %v: returned %v, want the job's error", finishErr, err)
		}
		if f := jobs.finished; f == nil || f.Status != jobStatus.Failed || f.Error != `plugin failed` {
			t.Errorf("finish error %v: finished %+v, want the failed job", finishErr, f)
		}
	}

}

// TestJobKeepalive refreshes the agent's claim every interval while the job runs, and stops when
// it ends.
func TestJobKeepalive(t *testing.T) {

	h, jobs := newFakeJobs()
	h.Janitor = &janitor.Janitor{Keepalive: 1}
	jobs.keepalives = make(chan int64, 10)

	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		h.jobKeepalive(done, 42, `agent-1`)
		close(stopped)
	}()

	select {
	case id := <-jobs.keepalives:
		if id != 42 {
			t.Errorf("kept job %d alive, want 42", id)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no keepalive within 3s of a 1s interval")
	}

	close(done)
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("keepalive still running after the job ended")
	}

}

// waitUntil polls done for up to 5 seconds and fails the test if it never holds.
func waitUntil(t *testing.T, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if done() {
			return
		}
	}
	t.Fatal("timed out waiting")
}
