package storetest

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/patterninc/heimdall/pkg/object/job"
	jobStatus "github.com/patterninc/heimdall/pkg/object/job/status"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// The queue invariant: every job that isn't final is on the queue. A job enters it when it's
// inserted and leaves it only in the same atomic step that gives it a final status (FAILED, KILLED,
// SUCCEEDED or CANCELED). Sync jobs are never queued, so a store keeps one only once it has ended.
//
// queueChecked wraps the store every job test uses and checks the invariant, for every job the
// fixture inserted, after every call that can change a job. A store that breaks it fails whichever
// test happened to make the call, not just the tests below.
type queueChecked struct {
	plugin.JobStore
	t  *testing.T
	fx Fixtures

	mu   sync.Mutex
	jobs map[int64]string // system id to job id, for every job inserted through this store
}

func newQueueChecked(t *testing.T, jobs plugin.JobStore, fx Fixtures) *queueChecked {
	return &queueChecked{JobStore: jobs, t: t, fx: fx, jobs: map[int64]string{}}
}

// scope makes failures show on t, a subtest, and checks only the jobs inserted from here on, until
// the returned func restores the fixture's own test.
func (q *queueChecked) scope(t *testing.T) (restore func()) {
	q.mu.Lock()
	defer q.mu.Unlock()
	parent := q.t
	q.t, q.jobs = t, map[int64]string{}
	return func() {
		q.mu.Lock()
		defer q.mu.Unlock()
		q.t = parent
	}
}

// forget stops checking a job: its test has ended and taken it off the queue.
func (q *queueChecked) forget(systemID int64) {
	q.mu.Lock()
	defer q.mu.Unlock()
	delete(q.jobs, systemID)
}

// check fails the test for every job that isn't final and isn't queued.
func (q *queueChecked) check(after string) {
	q.t.Helper()
	q.mu.Lock()
	defer q.mu.Unlock()
	for systemID, id := range q.jobs {
		got, err := q.JobStore.GetStatus(context.Background(), id)
		if errors.Is(err, plugin.ErrNotFound) {
			delete(q.jobs, systemID) // deleted: no job, no queue entry to miss
			continue
		}
		if err != nil {
			q.t.Errorf("after %s: read job %s: %v", after, id, err)
			continue
		}
		if !got.Status.IsFinal() && q.fx.Lease(q.t, systemID).State == NoLease {
			q.t.Errorf("after %s: job %s is %s but not on the queue; every job that isn't final must be", after, id, statusName(got.Status))
		}
	}
}

func (q *queueChecked) Insert(ctx context.Context, j *job.Job, commandID, clusterID string) error {
	err := q.JobStore.Insert(ctx, j, commandID, clusterID)
	if err == nil {
		q.mu.Lock()
		q.jobs[j.SystemID] = j.ID
		q.mu.Unlock()
	}
	q.check(`Insert`)
	return err
}

func (q *queueChecked) Cancel(ctx context.Context, id, user string) (bool, error) {
	defer q.check(`Cancel`)
	return q.JobStore.Cancel(ctx, id, user)
}

func (q *queueChecked) Claim(ctx context.Context, agent string, limit int) ([]*job.Job, error) {
	defer q.check(`Claim`)
	return q.JobStore.Claim(ctx, agent, limit)
}

func (q *queueChecked) SetRunning(ctx context.Context, agent string, j *job.Job) error {
	defer q.check(`SetRunning`)
	return q.JobStore.SetRunning(ctx, agent, j)
}

func (q *queueChecked) Finish(ctx context.Context, agent string, j *job.Job) error {
	defer q.check(`Finish as ` + statusName(j.Status) + ` by ` + agent)
	return q.JobStore.Finish(ctx, agent, j)
}

func (q *queueChecked) Keepalive(ctx context.Context, systemJobID int64, agent string) error {
	defer q.check(`Keepalive`)
	return q.JobStore.Keepalive(ctx, systemJobID, agent)
}

func (q *queueChecked) ClaimForCleanup(ctx context.Context, req plugin.CleanupRequest) (*plugin.CleanupClaims, error) {
	defer q.check(`ClaimForCleanup`)
	return q.JobStore.ClaimForCleanup(ctx, req)
}

func (q *queueChecked) HeartbeatCleanup(ctx context.Context, agent string, systemJobIDs []int64) error {
	defer q.check(`HeartbeatCleanup`)
	return q.JobStore.HeartbeatCleanup(ctx, agent, systemJobIDs)
}

func (q *queueChecked) FinalizeCleanup(ctx context.Context, agent string, systemJobIDs []int64) error {
	defer q.check(`FinalizeCleanup`)
	return q.JobStore.FinalizeCleanup(ctx, agent, systemJobIDs)
}

func (q *queueChecked) DeleteFinished(ctx context.Context, before time.Time) error {
	defer q.check(`DeleteFinished`)
	return q.JobStore.DeleteFinished(ctx, before)
}

var allStatuses = []jobStatus.Status{
	jobStatus.New, jobStatus.Accepted, jobStatus.Running, jobStatus.Canceling,
	jobStatus.Failed, jobStatus.Killed, jobStatus.Succeeded, jobStatus.Canceled,
}

func statusName(s jobStatus.Status) string {
	b, err := s.MarshalJSON()
	if err != nil {
		return fmt.Sprintf("status %d", s)
	}
	return string(b[1 : len(b)-1])
}

// queueStart is a state a job can be found in: its status and its queue entry.
type queueStart struct {
	name   string
	status jobStatus.Status
	lease  Lease
}

// queueStarts is every status with every queue entry it could have: a job that isn't final with
// each kind of entry, fresh, stale and past AWOL, and a final job with none. It includes states
// heimdall doesn't produce today (a NEW job held for cleanup), so a store can't lean on that.
func queueStarts() []queueStart {
	leases := []struct {
		name  string
		lease Lease
	}{
		{`unclaimed`, Lease{State: Unclaimed}},
		{`claimed`, Lease{State: Claimed, Agent: `agent-a`, HeartbeatAge: 5 * time.Second}},
		{`claimed, stale`, Lease{State: Claimed, Agent: `agent-a`, HeartbeatAge: time.Minute}},
		{`claimed, awol`, Lease{State: Claimed, Agent: `agent-a`, HeartbeatAge: 2 * time.Hour}},
		{`released`, Lease{State: Released, HeartbeatAge: time.Minute}},
		{`released, awol`, Lease{State: Released, HeartbeatAge: 2 * time.Hour}},
		{`cleaning`, Lease{State: Cleaning, Agent: thisJanitor, Attempts: 1, HeartbeatAge: 5 * time.Second}},
		{`cleaning, stale`, Lease{State: Cleaning, Agent: thisJanitor, Attempts: 1, HeartbeatAge: time.Minute}},
		{`cleaning, out of attempts`, Lease{State: Cleaning, Agent: thisJanitor, Attempts: 3, HeartbeatAge: time.Minute}},
	}
	var starts []queueStart
	for _, s := range allStatuses {
		if s.IsFinal() {
			starts = append(starts, queueStart{statusName(s) + `, not queued`, s, Lease{State: NoLease}})
			continue
		}
		for _, l := range leases {
			starts = append(starts, queueStart{statusName(s) + `, ` + l.name, s, l.lease})
		}
	}
	return starts
}

// queueOp is something the store can be asked to do to a job, whatever state it's in. An op may
// fail; it must never break the queue invariant.
type queueOp struct {
	name string
	do   func(f *jobFixture, j *job.Job) error
}

func queueOps() []queueOp {
	ctx := context.Background()
	cleanup := func(d plugin.CleanupDecision) func(f *jobFixture, j *job.Job) error {
		return func(f *jobFixture, j *job.Job) error {
			_, err := f.jobs.ClaimForCleanup(ctx, plugin.CleanupRequest{
				Agent: thisJanitor, Limit: 1000, StaleAfter: staleAfter, AWOLAfter: awolAfter,
				Decide: func(c plugin.CleanupCandidate) plugin.CleanupDecision {
					if c.Job.SystemID == j.SystemID {
						return d
					}
					return plugin.End // another test's leftover
				},
			})
			return err
		}
	}
	ops := []queueOp{
		{`SetRunning`, func(f *jobFixture, j *job.Job) error { return f.jobs.SetRunning(ctx, `agent-a`, j) }},
		{`Cancel`, func(f *jobFixture, j *job.Job) error { _, err := f.jobs.Cancel(ctx, j.ID, `bob`); return err }},
		{`Claim`, func(f *jobFixture, j *job.Job) error { _, err := f.jobs.Claim(ctx, `agent-b`, 10_000); return err }},
		{`Keepalive`, func(f *jobFixture, j *job.Job) error { return f.jobs.Keepalive(ctx, j.SystemID, `agent-a`) }},
		{`ClaimForCleanup, claim`, cleanup(plugin.Claim)},
		{`ClaimForCleanup, release`, cleanup(plugin.Release)},
		{`ClaimForCleanup, end`, cleanup(plugin.End)},
		{`HeartbeatCleanup`, func(f *jobFixture, j *job.Job) error {
			return f.jobs.HeartbeatCleanup(ctx, thisJanitor, []int64{j.SystemID})
		}},
		{`FinalizeCleanup`, func(f *jobFixture, j *job.Job) error {
			return f.jobs.FinalizeCleanup(ctx, thisJanitor, []int64{j.SystemID})
		}},
		{`DeleteFinished`, func(f *jobFixture, j *job.Job) error {
			return f.jobs.DeleteFinished(ctx, time.Now().Add(24*time.Hour))
		}},
	}
	// Finish by the agent that holds a claimed start, and by one that holds nothing
	for _, agent := range []string{`agent-a`, `agent-c`} {
		for _, s := range allStatuses {
			ops = append(ops, queueOp{`Finish as ` + statusName(s) + ` by ` + agent, func(f *jobFixture, j *job.Job) error {
				j.Status = s
				return f.jobs.Finish(ctx, agent, j)
			}})
		}
	}
	return ops
}

// testQueueInvariant asks the store to do everything it can do to a job, from every state a job
// can be in. Whatever the store refuses or changes, a job that isn't final stays on the queue;
// the fixture's store checks that after every call.
func (st *suite) testQueueInvariant(t *testing.T) {
	f := st.newJobFixture(t)
	f.drain(t)

	for _, start := range queueStarts() {
		for _, op := range queueOps() {
			t.Run(start.name+`/`+op.name, func(t *testing.T) {
				defer f.checked.scope(t)()
				j := f.insert(t, f.newJob(uniqueID(`invariant`), start.status, `alice`))
				f.fx.SetLease(t, j.SystemID, start.lease)
				_ = op.do(f, j) // refusing is fine; breaking the invariant isn't, and the store checks
			})
		}
	}
}

// testSyncJobInsertedOnlyWhenFinal: a sync job runs inside its request and is never queued, so a
// store keeps it only once it has ended. Insert refuses one that hasn't and stores nothing.
func (st *suite) testSyncJobInsertedOnlyWhenFinal(t *testing.T) {
	f := st.newJobFixture(t)
	ctx := context.Background()

	for _, s := range allStatuses {
		t.Run(statusName(s), func(t *testing.T) {
			j := f.newJob(uniqueID(`sync`), s, `alice`)
			j.IsSync = true
			// not f.insert: a sync job is never queued, so there's nothing to take off the queue
			err := f.jobs.Insert(ctx, j, f.command, f.cluster)
			_, getErr := f.jobs.Get(ctx, j.ID)
			switch {
			case s.IsFinal() && (err != nil || getErr != nil):
				t.Errorf("insert %v, get %v; want a final sync job stored", err, getErr)
			case !s.IsFinal() && (err == nil || !errors.Is(getErr, plugin.ErrNotFound)):
				t.Errorf("insert %v, get %v; want it refused and nothing stored", err, getErr)
			}
		})
	}
}

// testJobEndedByJanitor: an agent can come back after the janitor ended its job (it stalled past
// the AWOL timeout). Whatever it does then, the job keeps the status the janitor gave it.
func (st *suite) testJobEndedByJanitor(t *testing.T) {
	f := st.newJobFixture(t)
	ctx := context.Background()

	// ended runs a claimed job through the janitor: stale past AWOL, claimed, cleaned up, failed
	ended := func(t *testing.T, s jobStatus.Status) *job.Job {
		t.Helper()
		j := f.insert(t, f.newJob(uniqueID(`ended`), s, `alice`))
		f.setLease(t, j.SystemID, Cleaning, thisJanitor, 60, 1)
		if err := f.jobs.FinalizeCleanup(ctx, thisJanitor, []int64{j.SystemID}); err != nil {
			t.Fatal(err)
		}
		if got := f.get(t, j.ID).Status; got != jobStatus.Failed {
			t.Fatalf("janitor ended the job %s, want FAILED", statusName(got))
		}
		return j
	}

	t.Run(`SetRunning`, func(t *testing.T) {
		j := ended(t, jobStatus.Accepted)
		if err := f.jobs.SetRunning(ctx, `agent-a`, j); !errors.Is(err, plugin.ErrJobNotRunnable) {
			t.Errorf("SetRunning: %v, want ErrJobNotRunnable", err)
		}
		if got := f.get(t, j.ID).Status; got != jobStatus.Failed {
			t.Errorf("status %s, want FAILED kept", statusName(got))
		}
	})

	t.Run(`Finish as CANCELING`, func(t *testing.T) {
		j := ended(t, jobStatus.Running)
		j.Status = jobStatus.Canceling
		if err := f.jobs.Finish(ctx, `agent-a`, j); !errors.Is(err, plugin.ErrLeaseLost) {
			t.Errorf("Finish: %v, want ErrLeaseLost", err)
		}
		if got := f.get(t, j.ID).Status; got != jobStatus.Failed {
			t.Errorf("status %s, want FAILED kept", statusName(got))
		}
	})
}

// testJobCanceledBeforeRunning: a job canceled after an agent claimed it, but before the agent
// started it, isn't started: the cancel isn't lost, and the job stays queued for the janitor.
func (st *suite) testJobCanceledBeforeRunning(t *testing.T) {
	f := st.newJobFixture(t)
	ctx := context.Background()

	j := f.insert(t, f.newJob(uniqueID(`canceled`), jobStatus.Accepted, `alice`))
	f.setLease(t, j.SystemID, Claimed, `agent-a`, 5, 0)
	if ok, err := f.jobs.Cancel(ctx, j.ID, `bob`); err != nil || !ok {
		t.Fatalf("Cancel: %v, %v", ok, err)
	}

	if err := f.jobs.SetRunning(ctx, `agent-a`, j); !errors.Is(err, plugin.ErrJobNotRunnable) {
		t.Errorf("SetRunning: %v, want ErrJobNotRunnable", err)
	}
	if got := f.get(t, j.ID).Status; got != jobStatus.Canceling {
		t.Errorf("status %s, want CANCELING kept", statusName(got))
	}
}
