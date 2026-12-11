package storetest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/patterninc/heimdall/pkg/object/job"
	jobStatus "github.com/patterninc/heimdall/pkg/object/job/status"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// testLeaseChecksSeeTheJanitorsChange: a janitor changes a job's holder while it holds the job's
// lock. A store call that waits on that lock must act on the holder the janitor left, not the one
// it saw before waiting: otherwise an agent runs a job the janitor has taken over or released, or
// a janitor ends a job another janitor now holds. Every call that checks the holder must also take
// the lock in the janitor's order, or the same interleaving deadlocks.
func (st *suite) testLeaseChecksSeeTheJanitorsChange(t *testing.T) {

	tests := []struct {
		name       string
		holder     Lease // the job's entry before the janitor acts
		janitor    Lease // what the janitor changes it to while it holds the job's lock
		call       func(ctx context.Context, f *jobFixture, j *job.Job) error
		wantErr    error // nil: no error
		wantHolder string
	}{
		{
			name:    `SetRunning after the janitor claims the job for cleanup`,
			holder:  Lease{State: Claimed, Agent: `agent-a`},
			janitor: Lease{State: Cleaning, Agent: `janitor-b`, Attempts: 1},
			call: func(ctx context.Context, f *jobFixture, j *job.Job) error {
				return f.jobs.SetRunning(ctx, `agent-a`, j)
			},
			wantErr:    plugin.ErrLeaseLost,
			wantHolder: `janitor-b`,
		},
		{
			name:    `SetRunning after the janitor releases the job`,
			holder:  Lease{State: Claimed, Agent: `agent-a`},
			janitor: Lease{State: Released},
			call: func(ctx context.Context, f *jobFixture, j *job.Job) error {
				return f.jobs.SetRunning(ctx, `agent-a`, j)
			},
			wantErr:    plugin.ErrLeaseLost,
			wantHolder: ``,
		},
		{
			name:    `Finish after the janitor claims the job for cleanup`,
			holder:  Lease{State: Claimed, Agent: `agent-a`},
			janitor: Lease{State: Cleaning, Agent: `janitor-b`, Attempts: 1},
			call: func(ctx context.Context, f *jobFixture, j *job.Job) error {
				j.Status = jobStatus.Failed
				return f.jobs.Finish(ctx, `agent-a`, j)
			},
			wantErr:    plugin.ErrLeaseLost,
			wantHolder: `janitor-b`,
		},
		{
			name:    `FinalizeCleanup after another janitor takes the cleanup over`,
			holder:  Lease{State: Cleaning, Agent: `janitor-a`, Attempts: 1},
			janitor: Lease{State: Cleaning, Agent: `janitor-b`, Attempts: 2},
			call: func(ctx context.Context, f *jobFixture, j *job.Job) error {
				return f.jobs.FinalizeCleanup(ctx, `janitor-a`, []int64{j.SystemID})
			},
			wantHolder: `janitor-b`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := st.newJobFixture(t)
			j := f.insert(t, f.newJob(uniqueID(`lease`), jobStatus.Running, `alice`))
			f.fx.SetLease(t, j.SystemID, tt.holder)

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			changeLease := f.fx.LockJob(t, j.SystemID)
			done := make(chan error, 1)
			go func() { done <- tt.call(ctx, f, j) }()
			changeLease(tt.janitor)

			err := <-done
			if tt.wantErr == nil && err != nil || tt.wantErr != nil && !errors.Is(err, tt.wantErr) {
				t.Fatalf("error %v, want %v", err, tt.wantErr)
			}
			if holder := f.fx.Lease(t, j.SystemID).Agent; holder != tt.wantHolder {
				t.Errorf("held by %q, want %q", holder, tt.wantHolder)
			}
			if s := f.get(t, j.ID).Status; s != jobStatus.Running {
				t.Errorf("status %v, want it left RUNNING", s)
			}
		})
	}

}
