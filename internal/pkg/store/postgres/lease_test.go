package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/patterninc/heimdall/pkg/object/job"
	jobStatus "github.com/patterninc/heimdall/pkg/object/job/status"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// A janitor changes a job's holder while it holds the job's row lock. A store call that waits on
// that lock must act on the holder the janitor left, not the one it read before waiting: otherwise
// an agent runs a job the janitor has taken over or released, or a janitor ends a job another
// janitor now holds. Finish used to take active_jobs before jobs, the janitor's reverse order, so the
// same interleaving deadlocked.
func TestLeaseChecksSeeTheJanitorsChange(t *testing.T) {

	tests := []struct {
		name       string
		holder     string // the job's active_jobs row before the janitor acts
		janitor    string // what the janitor does to that row while it holds the job's lock
		call       func(ctx context.Context, f *jobFixture, j *job.Job) error
		wantErr    error // nil: no error
		wantHolder string
	}{
		{
			name:    `SetRunning after the janitor claims the job for cleanup`,
			holder:  `update active_jobs set agent_name = 'agent-a', routine_type_id = 1 where system_job_id = $1`,
			janitor: `update active_jobs set agent_name = 'janitor-b', routine_type_id = 2, attempt_count = 1 where system_job_id = $1`,
			call: func(ctx context.Context, f *jobFixture, j *job.Job) error {
				return f.jobs.SetRunning(ctx, `agent-a`, j)
			},
			wantErr:    plugin.ErrLeaseLost,
			wantHolder: `janitor-b`,
		},
		{
			name:    `SetRunning after the janitor releases the job`,
			holder:  `update active_jobs set agent_name = 'agent-a', routine_type_id = 1 where system_job_id = $1`,
			janitor: `update active_jobs set agent_name = null where system_job_id = $1`,
			call: func(ctx context.Context, f *jobFixture, j *job.Job) error {
				return f.jobs.SetRunning(ctx, `agent-a`, j)
			},
			wantErr:    plugin.ErrLeaseLost,
			wantHolder: ``,
		},
		{
			name:    `Finish after the janitor claims the job for cleanup`,
			holder:  `update active_jobs set agent_name = 'agent-a', routine_type_id = 1 where system_job_id = $1`,
			janitor: `update active_jobs set agent_name = 'janitor-b', routine_type_id = 2, attempt_count = 1 where system_job_id = $1`,
			call: func(ctx context.Context, f *jobFixture, j *job.Job) error {
				j.Status = jobStatus.Failed
				return f.jobs.Finish(ctx, `agent-a`, j)
			},
			wantErr:    plugin.ErrLeaseLost,
			wantHolder: `janitor-b`,
		},
		{
			name:    `FinalizeCleanup after another janitor takes the cleanup over`,
			holder:  `update active_jobs set agent_name = 'janitor-a', routine_type_id = 2, attempt_count = 1 where system_job_id = $1`,
			janitor: `update active_jobs set agent_name = 'janitor-b', attempt_count = 2 where system_job_id = $1`,
			call: func(ctx context.Context, f *jobFixture, j *job.Job) error {
				return f.jobs.FinalizeCleanup(ctx, `janitor-a`, []int64{j.SystemID})
			},
			wantHolder: `janitor-b`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newJobFixture(t)
			j := f.insert(t, uniqueID(`lease`))
			f.exec(t, tt.holder, j.SystemID)

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			janitor, err := f.db.NewSessionContext(ctx, true)
			if err != nil {
				t.Fatal(err)
			}
			defer janitor.Close()
			// as the janitor's pick does
			if _, err := janitor.Exec(`select system_job_id from jobs where system_job_id = $1 for update`, j.SystemID); err != nil {
				t.Fatal(err)
			}

			done := make(chan error, 1)
			go func() { done <- tt.call(ctx, f, j) }()
			f.waitBlockedBy(t, janitor)

			if _, err := janitor.Exec(tt.janitor, j.SystemID); err != nil {
				t.Fatalf("janitor: %v", err)
			}
			if err := janitor.Commit(); err != nil {
				t.Fatalf("janitor commit: %v", err)
			}

			err = <-done
			if tt.wantErr == nil && err != nil || tt.wantErr != nil && !errors.Is(err, tt.wantErr) {
				t.Fatalf("error %v, want %v", err, tt.wantErr)
			}
			if holder := f.holder(t, j.SystemID); holder != tt.wantHolder {
				t.Errorf("held by %q, want %q", holder, tt.wantHolder)
			}
			if status := f.status(t, j.SystemID); status != jobStatus.Running {
				t.Errorf("status %v, want it left RUNNING", status)
			}
		})
	}

}

// waitBlockedBy waits until another session waits on a lock that sess holds.
func (f *jobFixture) waitBlockedBy(t *testing.T, sess *Session) {
	t.Helper()
	row, err := sess.QueryRow(`select pg_backend_pid()`)
	if err != nil {
		t.Fatal(err)
	}
	var pid int
	if err := row.Scan(&pid); err != nil {
		t.Fatal(err)
	}
	watch, err := f.db.NewSession(false)
	if err != nil {
		t.Fatal(err)
	}
	defer watch.Close()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		row, err := watch.QueryRow(`select count(*) from pg_stat_activity where $1 = any(pg_blocking_pids(pid))`, pid)
		if err != nil {
			t.Fatal(err)
		}
		var waiting int
		if err := row.Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			return
		}
	}
	t.Fatal("the store call never waited on the janitor's lock")
}

// holder returns the agent or janitor holding a job, empty for none.
func (f *jobFixture) holder(t *testing.T, systemID int64) string {
	t.Helper()
	return f.scanString(t, `select coalesce(agent_name, '') from active_jobs where system_job_id = $1`, systemID)
}

// status returns a job's status.
func (f *jobFixture) status(t *testing.T, systemID int64) jobStatus.Status {
	t.Helper()
	sess, err := f.db.NewSession(false)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	row, err := sess.QueryRow(`select job_status_id from jobs where system_job_id = $1`, systemID)
	if err != nil {
		t.Fatal(err)
	}
	var s jobStatus.Status
	if err := row.Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func (f *jobFixture) scanString(t *testing.T, query string, args ...any) string {
	t.Helper()
	sess, err := f.db.NewSession(false)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	row, err := sess.QueryRow(query, args...)
	if err != nil {
		t.Fatal(err)
	}
	var s string
	if err := row.Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}
