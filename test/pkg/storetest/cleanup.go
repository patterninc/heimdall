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

const (
	thisJanitor  = `janitor-this`
	otherJanitor = `janitor-other`
	staleAfter   = 45 * time.Second
	awolAfter    = time.Hour
)

// lease returns the state of a job's queue entry, who holds it and its cleanup attempts.
func (f *jobFixture) lease(t *testing.T, systemID int64) (state LeaseState, agent string, attempts int) {
	t.Helper()
	l := f.fx.Lease(t, systemID)
	return l.State, l.Agent, l.Attempts
}

// setLease puts a queued job's entry in a state, with a heartbeat age in seconds.
func (f *jobFixture) setLease(t *testing.T, systemID int64, state LeaseState, agent string, heartbeatAge, attempts int) {
	t.Helper()
	f.fx.SetLease(t, systemID, Lease{State: state, Agent: agent, Attempts: attempts, HeartbeatAge: time.Duration(heartbeatAge) * time.Second})
}

// drain ends every job the janitor would pick, so a test starts from an empty batch. The suite's
// cases take their jobs off the queue when they end, but other tests may share the database.
func (f *jobFixture) drain(t *testing.T) {
	t.Helper()
	for range 100 {
		claims, err := f.jobs.ClaimForCleanup(context.Background(), plugin.CleanupRequest{
			Agent: thisJanitor, Limit: 100, StaleAfter: staleAfter, AWOLAfter: awolAfter,
			Decide: func(plugin.CleanupCandidate) plugin.CleanupDecision { return plugin.End },
		})
		if err != nil {
			t.Fatal(err)
		}
		if !claims.Found {
			return
		}
	}
	t.Fatal("jobs left to reap after 100 batches")
}

// testClaimForCleanup picks stale and canceling jobs, reports each as it found it, and carries out
// the decision for it: release, claim or end.
func (st *suite) testClaimForCleanup(t *testing.T) {
	f := st.newJobFixture(t)
	f.drain(t)

	tests := []struct {
		name         string
		status       jobStatus.Status
		lease        LeaseState
		heartbeatAge int
		attempts     int
		decision     plugin.CleanupDecision
		wantPicked   *plugin.CleanupCandidate // Cleaning, Attempts and AWOL; nil when not picked
		wantStatus   jobStatus.Status
		wantLease    LeaseState
		wantAttempts int
	}{
		{`stale running job, released`, jobStatus.Running, Claimed, 60, 0, plugin.Release,
			&plugin.CleanupCandidate{}, jobStatus.Running, Released, 0},
		{`stale running job, claimed`, jobStatus.Running, Claimed, 60, 0, plugin.Claim,
			&plugin.CleanupCandidate{}, jobStatus.Running, Cleaning, 1},
		{`stale running job, ended`, jobStatus.Running, Claimed, 60, 0, plugin.End,
			&plugin.CleanupCandidate{}, jobStatus.Failed, NoLease, 0},
		{`awol job`, jobStatus.Running, Claimed, 4000, 0, plugin.Claim,
			&plugin.CleanupCandidate{AWOL: true}, jobStatus.Running, Cleaning, 1},
		{`stale cleanup, claimed again`, jobStatus.Running, Cleaning, 60, 2, plugin.Claim,
			&plugin.CleanupCandidate{Cleaning: true, Attempts: 2}, jobStatus.Running, Cleaning, 3},
		{`stale cleanup of a canceling job, ended`, jobStatus.Canceling, Cleaning, 60, 3, plugin.End,
			&plugin.CleanupCandidate{Cleaning: true, Attempts: 3}, jobStatus.Canceled, NoLease, 0},
		{`canceling job its agent released`, jobStatus.Canceling, Released, 60, 0, plugin.Claim,
			&plugin.CleanupCandidate{}, jobStatus.Canceling, Cleaning, 1},
		{`fresh running job`, jobStatus.Running, Claimed, 5, 0, plugin.Claim,
			nil, jobStatus.Running, Claimed, 0},
		{`fresh cleanup`, jobStatus.Running, Cleaning, 5, 1, plugin.Claim,
			nil, jobStatus.Running, Cleaning, 1},
		{`released job waiting for an agent`, jobStatus.Running, Released, 60, 0, plugin.Claim,
			nil, jobStatus.Running, Released, 0},
		{`queued job never claimed`, jobStatus.New, Unclaimed, 0, 0, plugin.Claim,
			nil, jobStatus.New, Unclaimed, 0},
		{`canceled before an agent claimed it`, jobStatus.Canceling, Unclaimed, 0, 0, plugin.Claim,
			&plugin.CleanupCandidate{}, jobStatus.Canceling, Cleaning, 1},
	}

	jobs := make([]*job.Job, len(tests))
	byID := map[int64]int{}
	for i, tt := range tests {
		jobs[i] = f.insert(t, f.newJob(uniqueID(`cleanup`), tt.status, `alice`))
		f.setLease(t, jobs[i].SystemID, tt.lease, otherJanitor, tt.heartbeatAge, tt.attempts)
		byID[jobs[i].SystemID] = i
	}

	picked := map[int]plugin.CleanupCandidate{}
	claims, err := f.jobs.ClaimForCleanup(context.Background(), plugin.CleanupRequest{
		Agent: thisJanitor, Limit: 100, StaleAfter: staleAfter, AWOLAfter: awolAfter,
		Decide: func(c plugin.CleanupCandidate) plugin.CleanupDecision {
			i, ours := byID[c.Job.SystemID]
			if !ours {
				t.Errorf("picked job %s, which isn't this test's", c.Job.ID)
				return plugin.Release
			}
			picked[i] = c
			return tests[i].decision
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !claims.Found {
		t.Fatal("found no jobs")
	}

	var wantClaimed, wantEnded []string
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, wasPicked := picked[i]
			if wasPicked != (tt.wantPicked != nil) {
				t.Fatalf("picked: %v, want %v", wasPicked, tt.wantPicked != nil)
			}
			if wasPicked {
				w := tt.wantPicked
				if c.Cleaning != w.Cleaning || c.Attempts != w.Attempts || c.AWOL != w.AWOL {
					t.Errorf("candidate Cleaning %v, attempts %d, awol %v; want %v, %d, %v", c.Cleaning, c.Attempts, c.AWOL, w.Cleaning, w.Attempts, w.AWOL)
				}
				if c.Job.ID != jobs[i].ID || c.Job.Status != tt.status || c.Job.CommandID != f.command || c.Job.ClusterID != f.cluster {
					t.Errorf("candidate job %s, %v, %s/%s; want %s, %v, %s/%s", c.Job.ID, c.Job.Status, c.Job.CommandID, c.Job.ClusterID, jobs[i].ID, tt.status, f.command, f.cluster)
				}
				// the janitor labels its metrics with them
				if c.Job.CommandName != f.command || c.Job.ClusterName != f.cluster {
					t.Errorf("candidate job %s names %q/%q, want %q/%q", c.Job.ID, c.Job.CommandName, c.Job.ClusterName, f.command, f.cluster)
				}
			}
			if s := f.get(t, jobs[i].ID).Status; s != tt.wantStatus {
				t.Errorf("status %v, want %v", s, tt.wantStatus)
			}
			state, agent, attempts := f.lease(t, jobs[i].SystemID)
			if state != tt.wantLease || (state == Cleaning && attempts != tt.wantAttempts) {
				t.Errorf("lease %s with %d attempts, want %s with %d", state, attempts, tt.wantLease, tt.wantAttempts)
			}
			if wasPicked && tt.decision == plugin.Claim && agent != thisJanitor {
				t.Errorf("held by %q, want %q", agent, thisJanitor)
			}
		})
		if tt.wantPicked != nil && tt.decision == plugin.Claim {
			wantClaimed = append(wantClaimed, jobs[i].ID)
		}
		if tt.wantPicked != nil && tt.decision == plugin.End {
			wantEnded = append(wantEnded, jobs[i].ID)
		}
	}

	if got := jobIDs(claims.Claimed); !reflect.DeepEqual(got, wantClaimed) {
		t.Errorf("Claimed %v, want %v", got, wantClaimed)
	}
	if got := jobIDs(claims.Ended); !reflect.DeepEqual(got, wantEnded) {
		t.Errorf("ended %v, want %v", got, wantEnded)
	}
}

// testClaimForCleanupFindsNothing reports an empty batch.
func (st *suite) testClaimForCleanupFindsNothing(t *testing.T) {
	f := st.newJobFixture(t)
	f.drain(t)
	claims, err := f.jobs.ClaimForCleanup(context.Background(), plugin.CleanupRequest{
		Agent: thisJanitor, Limit: 10, StaleAfter: staleAfter, AWOLAfter: awolAfter,
		Decide: func(c plugin.CleanupCandidate) plugin.CleanupDecision {
			t.Errorf("picked job %s from an empty queue", c.Job.ID)
			return plugin.Claim
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if claims.Found || len(claims.Claimed) > 0 || len(claims.Ended) > 0 {
		t.Errorf("got %+v, want nothing found", claims)
	}
}

// testClaimForCleanupSkipsJobsTakenMeanwhile: two janitors can pick the same job when one claims
// it between the other's pick and its claim. The second must then leave the job alone rather than
// take over a fresh claim, or both run Cleanup and use up an attempt; and it must not end a job
// someone else now holds. Decide runs in that window, so each job's holder changes there.
func (st *suite) testClaimForCleanupSkipsJobsTakenMeanwhile(t *testing.T) {
	f := st.newJobFixture(t)
	f.drain(t)

	tests := []struct {
		name        string
		meanwhile   Lease // the job's entry once it has been picked
		decision    plugin.CleanupDecision
		wantClaimed bool
		wantLease   Lease // State, Agent and Attempts
	}{
		{`another janitor claimed it`, Lease{State: Cleaning, Agent: otherJanitor, Attempts: 1}, plugin.Claim,
			false, Lease{State: Cleaning, Agent: otherJanitor, Attempts: 1}},
		{`another janitor claimed it, ending`, Lease{State: Cleaning, Agent: otherJanitor, Attempts: 1}, plugin.End,
			false, Lease{State: Cleaning, Agent: otherJanitor, Attempts: 1}},
		{`an agent claimed it`, Lease{State: Claimed, Agent: `agent-a`}, plugin.Claim,
			false, Lease{State: Claimed, Agent: `agent-a`}},
		{`its queue entry is gone`, Lease{State: NoLease}, plugin.Claim,
			true, Lease{State: Cleaning, Agent: thisJanitor, Attempts: 1}},
	}

	jobs := make([]*job.Job, len(tests))
	byID := map[int64]int{}
	for i := range tests {
		// CANCELING and released by its agent: the janitor picks it
		jobs[i] = f.insert(t, f.newJob(uniqueID(`meanwhile`), jobStatus.Canceling, `alice`))
		f.setLease(t, jobs[i].SystemID, Released, ``, 60, 0)
		byID[jobs[i].SystemID] = i
	}

	picked := map[int]bool{}
	claims, err := f.jobs.ClaimForCleanup(context.Background(), plugin.CleanupRequest{
		Agent: thisJanitor, Limit: 100, StaleAfter: staleAfter, AWOLAfter: awolAfter,
		Decide: func(c plugin.CleanupCandidate) plugin.CleanupDecision {
			i, ours := byID[c.Job.SystemID]
			if !ours {
				t.Errorf("picked job %s, which isn't this test's", c.Job.ID)
				return plugin.Release
			}
			picked[i] = true
			f.fx.SetLease(t, c.Job.SystemID, tests[i].meanwhile)
			return tests[i].decision
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	var wantClaimed []string
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !picked[i] {
				t.Fatal("not picked")
			}
			if s := f.get(t, jobs[i].ID).Status; s != jobStatus.Canceling {
				t.Errorf("status %v, want it left %v", s, jobStatus.Canceling)
			}
			l := f.fx.Lease(t, jobs[i].SystemID)
			if l.State != tt.wantLease.State || l.Agent != tt.wantLease.Agent || l.Attempts != tt.wantLease.Attempts {
				t.Errorf("lease %s held by %q with %d attempts, want %s by %q with %d",
					l.State, l.Agent, l.Attempts, tt.wantLease.State, tt.wantLease.Agent, tt.wantLease.Attempts)
			}
		})
		if tt.wantClaimed {
			wantClaimed = append(wantClaimed, jobs[i].ID)
		}
	}

	if got := jobIDs(claims.Claimed); !reflect.DeepEqual(got, wantClaimed) {
		t.Errorf("Claimed %v, want %v", got, wantClaimed)
	}
	if len(claims.Ended) > 0 {
		t.Errorf("ended %v, want none: each job was taken after it was picked", jobIDs(claims.Ended))
	}
}

func jobIDs(jobs []*job.Job) []string {
	var ids []string
	for _, j := range jobs {
		ids = append(ids, j.ID)
	}
	return ids
}

// The janitor heartbeats only the claims it still holds. If it stalled past stale_job and another
// janitor took a job over, refreshing that job would keep the successor's claim alive for it,
// even after the successor died. An agent's RUN claim under the same name isn't the janitor's either.
func (st *suite) testHeartbeatCleanup(t *testing.T) {
	f := st.newJobFixture(t)

	tests := []struct {
		name      string
		holder    string
		lease     LeaseState
		wantFresh bool
	}{
		{`its own CLEANUP claim`, thisJanitor, Cleaning, true},
		{`a claim another janitor took over`, otherJanitor, Cleaning, false},
		{`a RUN claim under the same agent name`, thisJanitor, Claimed, false},
	}

	ids := make([]int64, len(tests))
	for i, tt := range tests {
		j := f.insert(t, f.newJob(uniqueID(`heartbeat`), jobStatus.Running, `alice`))
		f.setLease(t, j.SystemID, tt.lease, tt.holder, 60, 1)
		ids[i] = j.SystemID
	}

	if err := f.jobs.HeartbeatCleanup(context.Background(), thisJanitor, ids); err != nil {
		t.Fatal(err)
	}

	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if fresh := f.heartbeatAge(t, ids[i]) < 30*time.Second; fresh != tt.wantFresh {
				t.Errorf("heartbeat refreshed: %v, want %v", fresh, tt.wantFresh)
			}
		})
	}
}

// testFinalizeCleanup: FinalizeCleanup ends only jobs the janitor still holds, from their status at that moment.
func (st *suite) testFinalizeCleanup(t *testing.T) {
	f := st.newJobFixture(t)

	tests := []struct {
		name       string
		status     jobStatus.Status // when FinalizeCleanup runs
		holder     string           // agent name on the job's CLEANUP row; empty for no row
		wantStatus jobStatus.Status
		wantLease  LeaseState
	}{
		{`running job is failed`, jobStatus.Running, thisJanitor, jobStatus.Failed, NoLease},
		{`accepted job is failed`, jobStatus.Accepted, thisJanitor, jobStatus.Failed, NoLease},
		{`job canceled while it was cleaned up is canceled`, jobStatus.Canceling, thisJanitor, jobStatus.Canceled, NoLease},
		{`job its agent finished meanwhile is left alone`, jobStatus.Succeeded, ``, jobStatus.Succeeded, NoLease},
		{`job another janitor took over is left alone`, jobStatus.Running, otherJanitor, jobStatus.Running, Cleaning},
	}

	ids := make([]int64, len(tests))
	jobIDs := make([]string, len(tests))
	for i, tt := range tests {
		j := f.insert(t, f.newJob(uniqueID(`finalize`), tt.status, `alice`))
		if tt.holder == `` {
			f.setLease(t, j.SystemID, NoLease, ``, 0, 0)
		} else {
			f.setLease(t, j.SystemID, Cleaning, tt.holder, 0, 1)
		}
		ids[i], jobIDs[i] = j.SystemID, j.ID
	}

	if err := f.jobs.FinalizeCleanup(context.Background(), thisJanitor, ids); err != nil {
		t.Fatal(err)
	}

	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if s := f.get(t, jobIDs[i]).Status; s != tt.wantStatus {
				t.Errorf("status %v, want %v", s, tt.wantStatus)
			}
			if state, _, _ := f.lease(t, ids[i]); state != tt.wantLease {
				t.Errorf("lease %s, want %s", state, tt.wantLease)
			}
		})
	}

	if err := f.jobs.FinalizeCleanup(context.Background(), thisJanitor, nil); err != nil {
		t.Errorf("finalizing no jobs: %v", err)
	}
}

// testDeleteFinished deletes a job only once it has finished (failed, killed,
// succeeded or canceled) and hasn't changed since the cutoff. Jobs that haven't finished are never
// deleted, however old.
func (st *suite) testDeleteFinished(t *testing.T) {
	f := st.newJobFixture(t)

	const day = 24 * 60 * 60

	// jobs are inserted in this order, so system_job_id grows down the table; the last row is
	// expired, so every job above it was submitted before an expired job
	tests := []struct {
		name        string
		status      jobStatus.Status
		ageDays     int // days since the job last changed (updated_at)
		wantDeleted bool
	}{
		{`new job past retention is kept`, jobStatus.New, 40, false},
		{`accepted job past retention is kept`, jobStatus.Accepted, 40, false},
		{`running job past retention is kept`, jobStatus.Running, 40, false},
		{`canceling job past retention is kept`, jobStatus.Canceling, 40, false},
		{`running job within retention is kept`, jobStatus.Running, 1, false},
		{`succeeded job within retention is kept`, jobStatus.Succeeded, 10, false},
		{`failed job past retention is deleted`, jobStatus.Failed, 40, true},
		{`killed job past retention is deleted`, jobStatus.Killed, 40, true},
		{`canceled job past retention is deleted`, jobStatus.Canceled, 40, true},
		{`succeeded job past retention is deleted`, jobStatus.Succeeded, 40, true},
	}

	ids := make([]string, len(tests))
	for i, tt := range tests {
		j := f.insert(t, f.newJob(uniqueID(`retention`), jobStatus.Running, `alice`, `team:a`))
		f.fx.SetUpdated(t, j.SystemID, tt.status, time.Now().Add(-time.Duration(tt.ageDays*day)*time.Second))
		ids[i] = j.ID
	}

	if err := f.jobs.DeleteFinished(context.Background(), time.Now().AddDate(0, 0, -30)); err != nil {
		t.Fatal(err)
	}

	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := f.jobs.Get(context.Background(), ids[i])
			if deleted := errors.Is(err, plugin.ErrNotFound); deleted != tt.wantDeleted || (err != nil && !deleted) {
				t.Errorf("deleted = %v (%v), want %v", deleted, err, tt.wantDeleted)
			}
		})
	}
}
