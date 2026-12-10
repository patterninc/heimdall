package storetest

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/patterninc/heimdall/pkg/object/job"
	jobStatus "github.com/patterninc/heimdall/pkg/object/job/status"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// claimAll claims every queued job no agent holds, for agent, and returns the ones in ids. The
// test database is shared, so the claim may also pick up other tests' queued jobs; only store tests
// leave committed jobs that no agent holds, and none of them depends on that.
func (f *jobFixture) claimAll(t *testing.T, agent string, ids ...string) map[string]*job.Job {
	t.Helper()
	claimed, err := f.jobs.Claim(context.Background(), agent, 10_000)
	if err != nil {
		t.Fatal(err)
	}
	mine := map[string]*job.Job{}
	for _, j := range claimed {
		for _, id := range ids {
			if j.ID == id {
				mine[id] = j
			}
		}
	}
	return mine
}

// agentOf returns the agent that holds a queued job, and whether the job is queued at all.
func (f *jobFixture) agentOf(t *testing.T, systemID int64) (string, bool) {
	t.Helper()
	l := f.fx.Lease(t, systemID)
	return l.Agent, l.State != NoLease
}

// testJobClaim claims the queued jobs no agent holds, except CANCELING ones. A claimed job moves to
// ACCEPTED, unless it is RUNNING: then the janitor released it for this agent to resume. Claimed
// jobs come with what an agent needs to run them.
func (st *suite) testJobClaim(t *testing.T) {
	f := st.newJobFixture(t)
	agent := uniqueID(`agent`)

	queued := f.insert(t, f.newJob(uniqueID(`queued`), jobStatus.New, `alice`, `team:a`))
	released := f.insert(t, f.newJob(uniqueID(`released`), jobStatus.Running, `alice`))
	canceling := f.insert(t, f.newJob(uniqueID(`canceling`), jobStatus.Canceling, `alice`))
	held := f.insert(t, f.newJob(uniqueID(`held`), jobStatus.Accepted, `alice`))
	f.fx.SetLease(t, held.SystemID, Lease{State: Claimed, Agent: `someone-else`})
	syncJob := f.newJob(uniqueID(`sync`), jobStatus.Succeeded, `alice`)
	syncJob.IsSync = true
	syncJob = f.insert(t, syncJob)

	got := f.claimAll(t, agent, queued.ID, released.ID, canceling.ID, held.ID, syncJob.ID)

	tests := []struct {
		name        string
		j           *job.Job
		wantClaimed bool
		wantStatus  jobStatus.Status
	}{
		{`a new job`, queued, true, jobStatus.Accepted},
		{`a job released while running`, released, true, jobStatus.Running},
		{`a canceling job`, canceling, false, jobStatus.Canceling},
		{`a job another agent holds`, held, false, jobStatus.Accepted},
		{`a sync job`, syncJob, false, jobStatus.Succeeded},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, claimed := got[tt.j.ID]; claimed != tt.wantClaimed {
				t.Errorf("claimed: %v, want %v", claimed, tt.wantClaimed)
			}
			if s := f.get(t, tt.j.ID).Status; s != tt.wantStatus {
				t.Errorf("status %v, want %v", s, tt.wantStatus)
			}
			if a, _ := f.agentOf(t, tt.j.SystemID); tt.wantClaimed && a != agent {
				t.Errorf("held by %q, want %q", a, agent)
			}
		})
	}

	t.Run(`a claimed job comes with what the agent runs`, func(t *testing.T) {
		j := got[queued.ID]
		if j == nil {
			t.Fatal("not claimed")
		}
		v, want := viewJob(j), f.want(queued)
		// Claim reads ids, not names, and a job's attributes are written only once it runs
		want.CommandName, want.ClusterName, want.Attributes = ``, ``, nil
		want.Status = jobStatus.New // the claimed job as it was picked, before ACCEPTED
		if !reflect.DeepEqual(v, want) {
			t.Errorf("claimed\n%+v\nwant\n%+v", v, want)
		}
		if j.SystemID != queued.SystemID {
			t.Errorf("system id %d, want %d", j.SystemID, queued.SystemID)
		}
	})

	t.Run(`a claimed job isn't claimed again`, func(t *testing.T) {
		if again := f.claimAll(t, uniqueID(`agent`), queued.ID, released.ID); len(again) > 0 {
			t.Errorf("claimed again: %v", again)
		}
	})
}

// testJobClaimLimit claims no more jobs than asked for.
func (st *suite) testJobClaimLimit(t *testing.T) {
	f := st.newJobFixture(t)
	for range 3 {
		f.insert(t, f.newJob(uniqueID(`job`), jobStatus.New, `alice`))
	}
	claimed, err := f.jobs.Claim(context.Background(), uniqueID(`agent`), 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(claimed) != 2 {
		t.Errorf("claimed %d jobs, want 2", len(claimed))
	}
}

// testJobSetRunning moves a claimed job to RUNNING with its attributes; without attributes it
// keeps the ones already stored.
func (st *suite) testJobSetRunning(t *testing.T) {
	f := st.newJobFixture(t)
	ctx := context.Background()

	j := f.insert(t, f.newJob(uniqueID(`job`), jobStatus.Accepted, `alice`))
	f.setLease(t, j.SystemID, Claimed, `agent-a`, 5, 0)
	attributes := map[string]job.Attribute{`log`: {Kind: job.AttributeKindLink, Value: `https://example.com/log`}}
	j.JobAttributes = attributes
	if err := f.jobs.SetRunning(ctx, `agent-a`, j); err != nil {
		t.Fatal(err)
	}
	if got := f.get(t, j.ID); got.Status != jobStatus.Running || !reflect.DeepEqual(got.JobAttributes, attributes) {
		t.Errorf("status %v, attributes %v; want RUNNING, %v", got.Status, got.JobAttributes, attributes)
	}

	j.JobAttributes = nil
	if err := f.jobs.SetRunning(ctx, `agent-a`, j); err != nil {
		t.Fatal(err)
	}
	if got := f.get(t, j.ID); !reflect.DeepEqual(got.JobAttributes, attributes) {
		t.Errorf("attributes after SetRunning without any: %v, want %v kept", got.JobAttributes, attributes)
	}
}

// testJobFinish records an async job's outcome for the agent that holds it: status, error and
// attributes, and takes it off the queue. Finish without attributes keeps the ones stored.
func (st *suite) testJobFinish(t *testing.T) {
	f := st.newJobFixture(t)
	ctx := context.Background()

	j := f.insert(t, f.newJob(uniqueID(`job`), jobStatus.Running, `alice`))
	if !f.isQueued(t, j.SystemID) {
		t.Fatal("async job not queued")
	}
	f.setLease(t, j.SystemID, Claimed, `agent-a`, 5, 0)

	attributes := map[string]job.Attribute{`log`: {Kind: job.AttributeKindLink, Value: `https://example.com/log`}}
	j.Status, j.Error, j.JobAttributes = jobStatus.Failed, `plugin failed`, attributes
	if err := f.jobs.Finish(ctx, `agent-a`, j); err != nil {
		t.Fatal(err)
	}

	got := f.get(t, j.ID)
	if got.Status != jobStatus.Failed || got.Error != `plugin failed` || !reflect.DeepEqual(got.JobAttributes, attributes) {
		t.Errorf("after Finish: status %v, error %q, attributes %v; want %v, %q, %v",
			got.Status, got.Error, got.JobAttributes, jobStatus.Failed, `plugin failed`, attributes)
	}
	if f.isQueued(t, j.SystemID) {
		t.Error("job still queued after Finish")
	}

	kept := f.insert(t, f.newJob(uniqueID(`job`), jobStatus.Accepted, `alice`))
	f.setLease(t, kept.SystemID, Claimed, `agent-a`, 5, 0)
	kept.JobAttributes = attributes
	if err := f.jobs.SetRunning(ctx, `agent-a`, kept); err != nil {
		t.Fatal(err)
	}
	kept.Status, kept.JobAttributes = jobStatus.Succeeded, nil
	if err := f.jobs.Finish(ctx, `agent-a`, kept); err != nil {
		t.Fatal(err)
	}
	if got := f.get(t, kept.ID); !reflect.DeepEqual(got.JobAttributes, attributes) {
		t.Errorf("attributes after Finish without any: %v, want %v kept", got.JobAttributes, attributes)
	}
}

// testJobFinishCanceling: every job that hasn't reached a final status is on the queue. An agent
// that stops a canceled job finishes it as CANCELING: the job stays on the queue, released, for the
// janitor to run its plugin's Cleanup and end it CANCELED. Finish refuses any other status that
// isn't final, so no job can leave the queue unfinished.
func (st *suite) testJobFinishCanceling(t *testing.T) {
	f := st.newJobFixture(t)
	ctx := context.Background()

	j := f.insert(t, f.newJob(uniqueID(`job`), jobStatus.Running, `alice`))
	f.setLease(t, j.SystemID, Claimed, `agent-a`, 5, 0)

	j.Status = jobStatus.Canceling
	if err := f.jobs.Finish(ctx, `agent-a`, j); err != nil {
		t.Fatal(err)
	}
	if got := f.get(t, j.ID); got.Status != jobStatus.Canceling {
		t.Errorf("status %v, want %v", got.Status, jobStatus.Canceling)
	}
	if l := f.fx.Lease(t, j.SystemID); l.State != Released {
		t.Errorf("lease %+v after Finish as CANCELING, want %s: the janitor must still find the job", l, Released)
	}

	for _, s := range []jobStatus.Status{jobStatus.New, jobStatus.Accepted, jobStatus.Running} {
		other := f.insert(t, f.newJob(uniqueID(`job`), jobStatus.Running, `alice`))
		f.setLease(t, other.SystemID, Claimed, `agent-a`, 5, 0)
		other.Status = s
		if err := f.jobs.Finish(ctx, `agent-a`, other); err == nil {
			t.Errorf("Finish as %v succeeded, want an error: the status isn't final", s)
		}
		if l := f.fx.Lease(t, other.SystemID); l.State != Claimed {
			t.Errorf("lease %+v after a refused Finish as %v, want it kept %s", l, s, Claimed)
		}
	}
}

// testJobKeepalive refreshes only the agent's own RUN claim. When a janitor holds the job for
// cleanup, even a janitor in the same agent and so under the same name, Keepalive must leave that
// claim alone: otherwise a failed cleanup never goes stale and is never retried.
func (st *suite) testJobKeepalive(t *testing.T) {
	f := st.newJobFixture(t)
	agent := uniqueID(`agent`)

	tests := []struct {
		name      string
		agent     string
		lease     LeaseState // Claimed: a RUN claim; Cleaning: a CLEANUP one
		wantFresh bool
	}{
		{`the agent's own RUN claim`, agent, Claimed, true},
		{`a CLEANUP claim under the agent's name`, agent, Cleaning, false},
		{`another agent's RUN claim`, uniqueID(`other`), Claimed, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			j := f.insert(t, f.newJob(uniqueID(`job`), jobStatus.Running, `alice`))
			f.fx.SetLease(t, j.SystemID, Lease{State: tt.lease, Agent: tt.agent, Attempts: 1, HeartbeatAge: time.Minute})

			if err := f.jobs.Keepalive(context.Background(), j.SystemID, agent); err != nil {
				t.Fatal(err)
			}

			if fresh := f.heartbeatAge(t, j.SystemID) < 30*time.Second; fresh != tt.wantFresh {
				t.Errorf("heartbeat refreshed: %v, want %v", fresh, tt.wantFresh)
			}
		})
	}
}

func (f *jobFixture) heartbeatAge(t *testing.T, systemID int64) time.Duration {
	t.Helper()
	return f.fx.Lease(t, systemID).HeartbeatAge
}

// testJobFinishWithoutClaim: an agent can come back after losing its claim on a job: its heartbeat
// went stale and a janitor took the job for cleanup, or the janitor released it and another agent
// claimed it. Whatever the agent reports then, Finish returns ErrLeaseLost and leaves the job's
// status and the current holder's claim alone; otherwise a janitor loses its claim mid-cleanup and
// another one runs Cleanup again.
func (st *suite) testJobFinishWithoutClaim(t *testing.T) {
	f := st.newJobFixture(t)
	ctx := context.Background()

	holders := []struct {
		name  string
		lease Lease
	}{
		{`janitor cleaning`, Lease{State: Cleaning, Agent: thisJanitor, Attempts: 1, HeartbeatAge: 5 * time.Second}},
		{`another agent`, Lease{State: Claimed, Agent: `agent-b`, HeartbeatAge: 5 * time.Second}},
		{`released`, Lease{State: Released, HeartbeatAge: time.Minute}},
	}
	for _, h := range holders {
		for _, from := range []jobStatus.Status{jobStatus.Running, jobStatus.Canceling} {
			for _, to := range []jobStatus.Status{jobStatus.Canceling, jobStatus.Succeeded, jobStatus.Failed} {
				t.Run(h.name+`/`+statusName(from)+` to `+statusName(to), func(t *testing.T) {
					j := f.insert(t, f.newJob(uniqueID(`late`), from, `alice`))
					f.fx.SetLease(t, j.SystemID, h.lease)

					j.Status = to
					if err := f.jobs.Finish(ctx, `agent-a`, j); !errors.Is(err, plugin.ErrLeaseLost) {
						t.Errorf("late Finish: %v, want ErrLeaseLost", err)
					}

					if got := f.get(t, j.ID).Status; got != from {
						t.Errorf("status %s after a late Finish, want %s kept", statusName(got), statusName(from))
					}
					if l := f.fx.Lease(t, j.SystemID); l.State != h.lease.State || l.Agent != h.lease.Agent {
						t.Errorf("lease %+v after a late Finish, want %s by %q kept", l, h.lease.State, h.lease.Agent)
					}
				})
			}
		}
	}
}

// testJobSetRunningWithoutClaim: an agent can stall between claiming a job and starting it, long
// enough for the janitor to take the job or release it to another agent. SetRunning then returns
// ErrLeaseLost and changes nothing, so the agent doesn't run a job someone else now holds: two
// agents running the same plugin would repeat its side effects.
func (st *suite) testJobSetRunningWithoutClaim(t *testing.T) {
	f := st.newJobFixture(t)
	ctx := context.Background()

	holders := []struct {
		name  string
		lease Lease
	}{
		{`janitor cleaning`, Lease{State: Cleaning, Agent: thisJanitor, Attempts: 1, HeartbeatAge: 5 * time.Second}},
		{`another agent`, Lease{State: Claimed, Agent: `agent-b`, HeartbeatAge: 5 * time.Second}},
		{`released`, Lease{State: Released, HeartbeatAge: time.Minute}},
	}
	for _, h := range holders {
		for _, from := range []jobStatus.Status{jobStatus.Accepted, jobStatus.Running} {
			t.Run(h.name+`/`+statusName(from), func(t *testing.T) {
				j := f.insert(t, f.newJob(uniqueID(`late`), from, `alice`))
				f.fx.SetLease(t, j.SystemID, h.lease)

				if err := f.jobs.SetRunning(ctx, `agent-a`, j); !errors.Is(err, plugin.ErrLeaseLost) {
					t.Errorf("late SetRunning: %v, want ErrLeaseLost", err)
				}

				if got := f.get(t, j.ID).Status; got != from {
					t.Errorf("status %s after a late SetRunning, want %s kept", statusName(got), statusName(from))
				}
				if l := f.fx.Lease(t, j.SystemID); l.State != h.lease.State || l.Agent != h.lease.Agent {
					t.Errorf("lease %+v after a late SetRunning, want %s by %q kept", l, h.lease.State, h.lease.Agent)
				}
			})
		}
	}
}
