package janitor

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/job"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// deadlineRecorder records the deadline its Cleanup is given.
type deadlineRecorder struct {
	handler
	deadline *time.Time
}

func (d deadlineRecorder) Cleanup(ctx context.Context, _ string, _ *cluster.Cluster) error {
	deadline, ok := ctx.Deadline()
	if ok {
		*d.deadline = deadline
	}
	return nil
}

// hangingCleanup never finishes on its own: it returns only when its context is done.
type hangingCleanup struct{ handler }

func (hangingCleanup) Cleanup(ctx context.Context, _ string, _ *cluster.Cluster) error {
	<-ctx.Done()
	return ctx.Err()
}

// stuckCleanup never finishes on its own and ignores its context: it returns only when released.
type stuckCleanup struct {
	handler
	release <-chan struct{}
}

func (s stuckCleanup) Cleanup(context.Context, string, *cluster.Cluster) error {
	<-s.release
	return nil
}

func cleanupJob(command string) *job.Job {
	jb := &job.Job{CommandID: command}
	jb.ID = `job-1`
	return jb
}

// Every Cleanup call gets a deadline: cleanup_timeout, or the default when it isn't set.
func TestCleanupHasDeadline(t *testing.T) {
	tests := []struct {
		name    string
		timeout int
		want    time.Duration
	}{
		{`configured`, 42, 42 * time.Second},
		{`not set`, 0, defaultCleanupTimeout * time.Second},
		{`negative`, -1, defaultCleanupTimeout * time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var deadline time.Time
			j := &Janitor{CleanupTimeout: tt.timeout, commandHandlers: map[string]plugin.Handler{`cmd`: deadlineRecorder{deadline: &deadline}}}

			start := time.Now()
			if err := j.cleanup(cleanupJob(`cmd`)); err != nil {
				t.Fatal(err)
			}
			if deadline.IsZero() {
				t.Fatal("Cleanup got no deadline")
			}
			if got := deadline.Sub(start); got < tt.want-time.Second || got > tt.want+time.Second {
				t.Errorf("Cleanup deadline is %v away, want about %v", got, tt.want)
			}
		})
	}
}

// A Cleanup that hangs is cut off at its deadline, so it can't stall the janitor, whether it stops
// when its context is done or ignores the context altogether.
func TestCleanupHangingIsCutOff(t *testing.T) {
	stuck := make(chan struct{})
	defer close(stuck) // let the plugin that ignores its deadline return once the test is done

	for name, h := range map[string]plugin.Handler{
		`respects its deadline`: hangingCleanup{},
		`ignores its deadline`:  stuckCleanup{release: stuck},
	} {
		t.Run(name, func(t *testing.T) {
			j := &Janitor{CleanupTimeout: 1, commandHandlers: map[string]plugin.Handler{`cmd`: h}}

			done := make(chan error, 1)
			go func() { done <- j.cleanup(cleanupJob(`cmd`)) }()

			select {
			case err := <-done:
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Errorf("got %v, want %v", err, context.DeadlineExceeded)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("a hanging Cleanup wasn't cut off at its deadline")
			}
		})
	}
}
