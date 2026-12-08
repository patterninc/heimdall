package postgres

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/patterninc/heimdall/internal/pkg/database"
	"github.com/patterninc/heimdall/pkg/object/job"
	jobStatus "github.com/patterninc/heimdall/pkg/object/job/status"
	"github.com/patterninc/heimdall/pkg/plugin"
	"github.com/patterninc/heimdall/test/pkg/testdb"
)

const (
	thisJanitor  = `janitor-this`
	otherJanitor = `janitor-other`
	staleAfter   = 45 * time.Second
	awolAfter    = time.Hour
)

// states of a job's active_jobs row
const (
	noRow     = `no row`
	claimed   = `claimed`   // an agent runs the job
	released  = `released`  // no agent, heartbeat kept from the agent that lost it
	unclaimed = `unclaimed` // no agent and no heartbeat: never claimed
	cleaning  = `cleaning`  // a janitor holds the job for cleanup
)

// lease returns the state of a job's active_jobs row, who holds it and its cleanup attempts.
func (f *jobFixture) lease(t *testing.T, systemID int64) (state, agent string, attempts int) {
	t.Helper()
	sess, err := f.db.NewSession(false)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	row, err := sess.QueryRow(`select count(*) > 0, coalesce(max(agent_name), ''), bool_or(last_heartbeat is not null), coalesce(max(routine_type_id), 0), coalesce(max(attempt_count), 0)
		from active_jobs where system_job_id = $1`, systemID)
	if err != nil {
		t.Fatal(err)
	}
	var hasRow bool
	var hasHeartbeat *bool
	var routine int
	if err := row.Scan(&hasRow, &agent, &hasHeartbeat, &routine, &attempts); err != nil {
		t.Fatal(err)
	}
	switch {
	case !hasRow:
		return noRow, ``, 0
	case routine == routineCleanup:
		return cleaning, agent, attempts
	case agent != ``:
		return claimed, agent, attempts
	case hasHeartbeat != nil && *hasHeartbeat:
		return released, ``, attempts
	default:
		return unclaimed, ``, attempts
	}
}

// setLease puts a queued job's active_jobs row in a state, with a heartbeat age in seconds.
func (f *jobFixture) setLease(t *testing.T, systemID int64, state, agent string, heartbeatAge, attempts int) {
	t.Helper()
	switch state {
	case noRow:
		f.exec(t, `delete from active_jobs where system_job_id = $1`, systemID)
	case claimed:
		f.exec(t, `update active_jobs set agent_name = $2, last_heartbeat = extract(epoch from now())::int - $3::int, routine_type_id = 1, attempt_count = 0 where system_job_id = $1`, systemID, agent, heartbeatAge)
	case released:
		f.exec(t, `update active_jobs set agent_name = null, last_heartbeat = extract(epoch from now())::int - $2::int where system_job_id = $1`, systemID, heartbeatAge)
	case cleaning:
		f.exec(t, `update active_jobs set agent_name = $2, last_heartbeat = extract(epoch from now())::int - $3::int, routine_type_id = 2, attempt_count = $4 where system_job_id = $1`, systemID, agent, heartbeatAge, attempts)
	}
}

// drain ends every job the janitor would pick, so a test starts from an empty batch. Tests in this
// package share a schema, and earlier tests leave canceling and stale jobs behind.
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

// TestClaimForCleanup picks stale and canceling jobs, reports each as it found it, and carries out
// the decision for it: release, claim or end.
func TestClaimForCleanup(t *testing.T) {
	f := newJobFixture(t)
	f.drain(t)

	tests := []struct {
		name         string
		status       jobStatus.Status
		lease        string
		heartbeatAge int
		attempts     int
		decision     plugin.CleanupDecision
		wantPicked   *plugin.CleanupCandidate // Cleaning, Attempts and AWOL; nil when not picked
		wantStatus   jobStatus.Status
		wantLease    string
		wantAttempts int
	}{
		{`stale running job, released`, jobStatus.Running, claimed, 60, 0, plugin.Release,
			&plugin.CleanupCandidate{}, jobStatus.Running, released, 0},
		{`stale running job, claimed`, jobStatus.Running, claimed, 60, 0, plugin.Claim,
			&plugin.CleanupCandidate{}, jobStatus.Running, cleaning, 1},
		{`stale running job, ended`, jobStatus.Running, claimed, 60, 0, plugin.End,
			&plugin.CleanupCandidate{}, jobStatus.Failed, noRow, 0},
		{`awol job`, jobStatus.Running, claimed, 4000, 0, plugin.Claim,
			&plugin.CleanupCandidate{AWOL: true}, jobStatus.Running, cleaning, 1},
		{`stale cleanup, claimed again`, jobStatus.Running, cleaning, 60, 2, plugin.Claim,
			&plugin.CleanupCandidate{Cleaning: true, Attempts: 2}, jobStatus.Running, cleaning, 3},
		{`stale cleanup of a canceling job, ended`, jobStatus.Canceling, cleaning, 60, 3, plugin.End,
			&plugin.CleanupCandidate{Cleaning: true, Attempts: 3}, jobStatus.Canceled, noRow, 0},
		{`canceling job no agent holds`, jobStatus.Canceling, noRow, 0, 0, plugin.Claim,
			&plugin.CleanupCandidate{}, jobStatus.Canceling, cleaning, 1},
		{`fresh running job`, jobStatus.Running, claimed, 5, 0, plugin.Claim,
			nil, jobStatus.Running, claimed, 0},
		{`fresh cleanup`, jobStatus.Running, cleaning, 5, 1, plugin.Claim,
			nil, jobStatus.Running, cleaning, 1},
		{`released job waiting for an agent`, jobStatus.Running, released, 60, 0, plugin.Claim,
			nil, jobStatus.Running, released, 0},
		{`queued job never claimed`, jobStatus.New, unclaimed, 0, 0, plugin.Claim,
			nil, jobStatus.New, unclaimed, 0},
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
					t.Errorf("candidate cleaning %v, attempts %d, awol %v; want %v, %d, %v", c.Cleaning, c.Attempts, c.AWOL, w.Cleaning, w.Attempts, w.AWOL)
				}
				if c.Job.ID != jobs[i].ID || c.Job.Status != tt.status || c.Job.CommandID != f.command || c.Job.ClusterID != f.cluster {
					t.Errorf("candidate job %s, %v, %s/%s; want %s, %v, %s/%s", c.Job.ID, c.Job.Status, c.Job.CommandID, c.Job.ClusterID, jobs[i].ID, tt.status, f.command, f.cluster)
				}
			}
			if s := f.get(t, jobs[i].ID).Status; s != tt.wantStatus {
				t.Errorf("status %v, want %v", s, tt.wantStatus)
			}
			state, agent, attempts := f.lease(t, jobs[i].SystemID)
			if state != tt.wantLease || (state == cleaning && attempts != tt.wantAttempts) {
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
		t.Errorf("claimed %v, want %v", got, wantClaimed)
	}
	if got := jobIDs(claims.Ended); !reflect.DeepEqual(got, wantEnded) {
		t.Errorf("ended %v, want %v", got, wantEnded)
	}
}

// TestClaimForCleanupFindsNothing reports an empty batch.
func TestClaimForCleanupFindsNothing(t *testing.T) {
	f := newJobFixture(t)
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

func jobIDs(jobs []*job.Job) []string {
	var ids []string
	for _, j := range jobs {
		ids = append(ids, j.ID)
	}
	return ids
}

// The janitor claims a job only if nobody holds it: no row, a row no agent holds, or a stale one.
// Two janitors can pick the same job when one commits its claim between the other's snapshot and
// its claim; the second must then leave the job alone rather than overwrite a fresh claim, or both
// run Cleanup and use up an attempt.
func TestClaimTakesOnlyUnheldJobs(t *testing.T) {

	sess, err := testdb.Open(t).NewSession(true) // rolled back on Close
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	base := -time.Now().UnixMicro() // ids no real job or other run uses

	tests := []struct {
		name         string
		row          string // insert for the job's active_jobs row; `` for none
		wantClaimed  bool
		wantAttempts int // when claimed
	}{
		{`no row`, ``, true, 1},
		{`released by its agent`, `insert into active_jobs (system_job_id, last_heartbeat) values ($1, extract(epoch from now())::int - 60)`, true, 1},
		{`stale agent`, `insert into active_jobs (system_job_id, agent_name, last_heartbeat) values ($1, 'agent', extract(epoch from now())::int - 60)`, true, 1},
		{`stale cleanup by another janitor`, `insert into active_jobs (system_job_id, agent_name, last_heartbeat, routine_type_id, attempt_count) values ($1, 'other', extract(epoch from now())::int - 60, 2, 1)`, true, 2},
		{`fresh cleanup by another janitor`, `insert into active_jobs (system_job_id, agent_name, last_heartbeat, routine_type_id, attempt_count) values ($1, 'other', extract(epoch from now())::int - 5, 2, 1)`, false, 0},
		{`fresh agent`, `insert into active_jobs (system_job_id, agent_name, last_heartbeat) values ($1, 'agent', extract(epoch from now())::int - 5)`, false, 0},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id := base - int64(i)
			if tt.row != `` {
				mustExec(t, sess, tt.row, id)
			}

			held, err := claimForCleanup(sess, id, thisJanitor, seconds(staleAfter))
			if err != nil {
				t.Fatal(err)
			}
			if held != tt.wantClaimed {
				t.Fatalf("claimed: %v, want %v", held, tt.wantClaimed)
			}

			row, err := sess.QueryRow(`select coalesce(agent_name, ''), attempt_count from active_jobs where system_job_id = $1`, id)
			if err != nil {
				t.Fatal(err)
			}
			var agent string
			var attempts int
			if err := row.Scan(&agent, &attempts); err != nil {
				t.Fatal(err)
			}
			if got := agent == thisJanitor; got != tt.wantClaimed {
				t.Errorf("held by %q; want this janitor: %v", agent, tt.wantClaimed)
			}
			if tt.wantClaimed && attempts != tt.wantAttempts {
				t.Errorf("attempts %d, want %d", attempts, tt.wantAttempts)
			}
		})
	}

}

// The janitor heartbeats only the claims it still holds. If it stalled past stale_job and another
// janitor took a job over, refreshing that job would keep the successor's claim alive for it,
// even after the successor died. An agent's RUN claim under the same name isn't the janitor's either.
func TestHeartbeatCleanup(t *testing.T) {
	f := newJobFixture(t)

	tests := []struct {
		name      string
		holder    string
		lease     string
		wantFresh bool
	}{
		{`its own CLEANUP claim`, thisJanitor, cleaning, true},
		{`a claim another janitor took over`, otherJanitor, cleaning, false},
		{`a RUN claim under the same agent name`, thisJanitor, claimed, false},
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

// FinalizeCleanup ends only jobs the janitor still holds, from their status at that moment.
func TestFinalizeCleanup(t *testing.T) {
	f := newJobFixture(t)

	tests := []struct {
		name       string
		status     jobStatus.Status // when FinalizeCleanup runs
		holder     string           // agent name on the job's CLEANUP row; empty for no row
		wantStatus jobStatus.Status
		wantLease  string
	}{
		{`running job is failed`, jobStatus.Running, thisJanitor, jobStatus.Failed, noRow},
		{`accepted job is failed`, jobStatus.Accepted, thisJanitor, jobStatus.Failed, noRow},
		{`job canceled while it was cleaned up is canceled`, jobStatus.Canceling, thisJanitor, jobStatus.Canceled, noRow},
		{`job its agent finished meanwhile is left alone`, jobStatus.Succeeded, ``, jobStatus.Succeeded, noRow},
		{`job another janitor took over is left alone`, jobStatus.Running, otherJanitor, jobStatus.Running, cleaning},
	}

	ids := make([]int64, len(tests))
	jobIDs := make([]string, len(tests))
	for i, tt := range tests {
		j := f.insert(t, f.newJob(uniqueID(`finalize`), tt.status, `alice`))
		if tt.holder == `` {
			f.setLease(t, j.SystemID, noRow, ``, 0, 0)
		} else {
			f.setLease(t, j.SystemID, cleaning, tt.holder, 0, 1)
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

// TestDeleteFinished deletes a job, with its tags, only once it has finished (failed, killed,
// succeeded or canceled) and hasn't changed since the cutoff. Jobs that haven't finished are never
// deleted, however old.
func TestDeleteFinished(t *testing.T) {
	f := newJobFixture(t)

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

	ids := make([]int64, len(tests))
	for i, tt := range tests {
		j := f.insert(t, f.newJob(uniqueID(`retention`), jobStatus.Running, `alice`, `team:a`))
		f.exec(t, `update jobs set job_status_id = $2, updated_at = extract(epoch from now())::int - $3::int where system_job_id = $1`, j.SystemID, tt.status, tt.ageDays*day)
		ids[i] = j.SystemID
	}

	if err := f.jobs.DeleteFinished(context.Background(), time.Now().AddDate(0, 0, -30)); err != nil {
		t.Fatal(err)
	}

	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, table := range []string{`jobs`, `job_tags`, `job_cluster_tags`, `job_command_tags`} {
				if deleted := f.count(t, table, ids[i]) == 0; deleted != tt.wantDeleted {
					t.Errorf("rows in %s deleted = %v, want %v", table, deleted, tt.wantDeleted)
				}
			}
		})
	}
}

func (f *jobFixture) count(t *testing.T, table string, systemID int64) int {
	t.Helper()
	sess, err := f.db.NewSession(false)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	row, err := sess.QueryRow(fmt.Sprintf(`select count(*) from %s where system_job_id = $1`, table), systemID)
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := row.Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func mustExec(t *testing.T, sess *database.Session, query string, args ...any) {
	t.Helper()
	if _, err := sess.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}
