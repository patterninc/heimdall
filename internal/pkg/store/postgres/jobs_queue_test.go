package postgres

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/patterninc/heimdall/pkg/object/job"
	jobStatus "github.com/patterninc/heimdall/pkg/object/job/status"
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
	sess, err := f.db.NewSession(false)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	row, err := sess.QueryRow(`select coalesce(agent_name, '') from active_jobs where system_job_id = $1`, systemID)
	if err != nil {
		t.Fatal(err)
	}
	var agent string
	if err := row.Scan(&agent); errors.Is(err, sql.ErrNoRows) {
		return ``, false
	} else if err != nil {
		t.Fatal(err)
	}
	return agent, true
}

// TestJobClaim claims the queued jobs no agent holds, except CANCELING ones. A claimed job moves to
// ACCEPTED, unless it is RUNNING: then the janitor released it for this agent to resume. Claimed
// jobs come with what an agent needs to run them.
func TestJobClaim(t *testing.T) {
	f := newJobFixture(t)
	agent := uniqueID(`agent`)

	queued := f.insert(t, f.newJob(uniqueID(`queued`), jobStatus.New, `alice`, `team:a`))
	released := f.insert(t, f.newJob(uniqueID(`released`), jobStatus.Running, `alice`))
	canceling := f.insert(t, f.newJob(uniqueID(`canceling`), jobStatus.Canceling, `alice`))
	held := f.insert(t, f.newJob(uniqueID(`held`), jobStatus.Accepted, `alice`))
	f.exec(t, `update active_jobs set agent_name = 'someone-else', last_heartbeat = extract(epoch from now())::int where system_job_id = $1`, held.SystemID)
	syncJob := f.newJob(uniqueID(`sync`), jobStatus.Running, `alice`)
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
		{`a sync job`, syncJob, false, jobStatus.Running},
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

// TestJobClaimLimit claims no more jobs than asked for.
func TestJobClaimLimit(t *testing.T) {
	f := newJobFixture(t)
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

// TestJobSetRunning moves a claimed job to RUNNING with its attributes; without attributes it
// keeps the ones already stored.
func TestJobSetRunning(t *testing.T) {
	f := newJobFixture(t)
	ctx := context.Background()

	j := f.insert(t, f.newJob(uniqueID(`job`), jobStatus.Accepted, `alice`))
	attributes := map[string]job.Attribute{`log`: {Kind: job.AttributeKindLink, Value: `https://example.com/log`}}
	j.JobAttributes = attributes
	if err := f.jobs.SetRunning(ctx, j); err != nil {
		t.Fatal(err)
	}
	if got := f.get(t, j.ID); got.Status != jobStatus.Running || !reflect.DeepEqual(got.JobAttributes, attributes) {
		t.Errorf("status %v, attributes %v; want RUNNING, %v", got.Status, got.JobAttributes, attributes)
	}

	j.JobAttributes = nil
	if err := f.jobs.SetRunning(ctx, j); err != nil {
		t.Fatal(err)
	}
	if got := f.get(t, j.ID); !reflect.DeepEqual(got.JobAttributes, attributes) {
		t.Errorf("attributes after SetRunning without any: %v, want %v kept", got.JobAttributes, attributes)
	}
}

// TestJobFinish records an async job's outcome: status, error (cut to the column's 1024
// characters) and attributes, and takes it off the queue. A later Finish without attributes keeps
// the ones already stored.
func TestJobFinish(t *testing.T) {
	f := newJobFixture(t)
	ctx := context.Background()

	j := f.insert(t, f.newJob(uniqueID(`job`), jobStatus.Running, `alice`))
	if !f.isQueued(t, j.SystemID) {
		t.Fatal("async job not queued")
	}

	attributes := map[string]job.Attribute{`log`: {Kind: job.AttributeKindLink, Value: `https://example.com/log`}}
	j.Status, j.Error, j.JobAttributes = jobStatus.Failed, strings.Repeat(`e`, 2000), attributes
	if err := f.jobs.Finish(ctx, j); err != nil {
		t.Fatal(err)
	}

	got := f.get(t, j.ID)
	if got.Status != jobStatus.Failed || got.Error != strings.Repeat(`e`, 1024) || !reflect.DeepEqual(got.JobAttributes, attributes) {
		t.Errorf("after Finish: status %v, error of %d chars, attributes %v; want %v, 1024, %v",
			got.Status, len(got.Error), got.JobAttributes, jobStatus.Failed, attributes)
	}
	if f.isQueued(t, j.SystemID) {
		t.Error("job still queued after Finish")
	}

	j.JobAttributes = nil
	if err := f.jobs.Finish(ctx, j); err != nil {
		t.Fatal(err)
	}
	if got := f.get(t, j.ID); !reflect.DeepEqual(got.JobAttributes, attributes) {
		t.Errorf("attributes after Finish without any: %v, want %v kept", got.JobAttributes, attributes)
	}
}

// TestJobKeepalive refreshes only the agent's own RUN claim. When a janitor holds the job for
// cleanup, even a janitor in the same agent and so under the same name, Keepalive must leave that
// claim alone: otherwise a failed cleanup never goes stale and is never retried.
func TestJobKeepalive(t *testing.T) {
	f := newJobFixture(t)
	agent := uniqueID(`agent`)

	tests := []struct {
		name      string
		agent     string
		routine   int // 1 RUN, 2 CLEANUP
		wantFresh bool
	}{
		{`the agent's own RUN claim`, agent, 1, true},
		{`a CLEANUP claim under the agent's name`, agent, 2, false},
		{`another agent's RUN claim`, uniqueID(`other`), 1, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			j := f.insert(t, f.newJob(uniqueID(`job`), jobStatus.Running, `alice`))
			f.exec(t, `update active_jobs set agent_name = $2, routine_type_id = $3, last_heartbeat = extract(epoch from now())::int - 60 where system_job_id = $1`,
				j.SystemID, tt.agent, tt.routine)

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
	sess, err := f.db.NewSession(false)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	row, err := sess.QueryRow(`select extract(epoch from now())::int - last_heartbeat from active_jobs where system_job_id = $1`, systemID)
	if err != nil {
		t.Fatal(err)
	}
	var seconds int
	if err := row.Scan(&seconds); err != nil {
		t.Fatal(err)
	}
	return time.Duration(seconds) * time.Second
}
