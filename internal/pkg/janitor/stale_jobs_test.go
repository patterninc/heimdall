package janitor

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/patterninc/heimdall/internal/pkg/database"
	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/job"
	jobStatus "github.com/patterninc/heimdall/pkg/object/job/status"
	"github.com/patterninc/heimdall/pkg/plugin"
	"github.com/patterninc/heimdall/test/pkg/testdb"
)

// states of a job's active_jobs row
const (
	noRow     = `no row`
	claimed   = `claimed`   // an agent runs the job
	released  = `released`  // no agent, heartbeat kept from the agent that lost it
	unclaimed = `unclaimed` // no agent and no heartbeat: never claimed
	cleaning  = `cleaning`  // a janitor holds the job for cleanup
)

// the agent name of the janitor under test, and of another janitor
const (
	thisJanitor  = `janitor-test-agent`
	otherJanitor = `janitor-test-other`
)

// failingCleanup is a command plugin whose Cleanup always fails.
type failingCleanup struct{ handler }

func (failingCleanup) Cleanup(context.Context, string, *cluster.Cluster) error {
	return errors.New("cleanup failed")
}

// forbiddenCleanup is a command plugin whose Cleanup must not be called.
type forbiddenCleanup struct {
	handler
	t *testing.T
}

func (f forbiddenCleanup) Cleanup(_ context.Context, jobID string, _ *cluster.Cluster) error {
	f.t.Errorf("Cleanup called for job %s", jobID)
	return nil
}

// TestStaleJobs runs the janitor's claim, Cleanup and finalize steps until nothing is left to act on,
// inside a transaction that is rolled back. It runs under `make test-integration` (see testdb).
func TestStaleJobs(t *testing.T) {

	sess, err := testdb.Open(t).NewSession(true)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	const (
		resumable = `janitor-test-resumable`
		plain     = `janitor-test-plain`
		failing   = `janitor-test-failing`
		forbidden = `janitor-test-forbidden`
		clusterID = `janitor-test-cluster`
	)
	for _, command := range []string{resumable, plain, failing, forbidden} {
		mustExec(t, sess, `insert into commands (command_status_id, command_id, command_name, command_version, command_plugin, username, is_sync) values (1, $1, $1, '1', 'test', 'test', false)`, command)
	}
	mustExec(t, sess, `insert into clusters (cluster_status_id, cluster_id, cluster_name, cluster_version, username) values (1, $1, $1, '1', 'test')`, clusterID)

	tests := []struct {
		name         string
		command      string
		status       jobStatus.Status
		lease        string
		heartbeatAge int // seconds since the last heartbeat of a claimed, released or cleaning job
		attempts     int // cleanup attempts of a cleaning job
		wantStatus   jobStatus.Status
		wantLease    string
		wantAttempts int // cleanup attempts, when wantLease is cleaning
	}{
		{`running resumable job stale past stale_job is released`, resumable, jobStatus.Running, claimed, 60, 0, jobStatus.Running, released, 0},
		{`running resumable job with a fresh heartbeat is left alone`, resumable, jobStatus.Running, claimed, 30, 0, jobStatus.Running, claimed, 0},
		{`released job waiting for an agent is left alone`, resumable, jobStatus.Running, released, 60, 0, jobStatus.Running, released, 0},
		{`released job stale past awol_timeout is failed`, resumable, jobStatus.Running, released, 4000, 0, jobStatus.Failed, noRow, 0},
		{`running resumable job stale past awol_timeout is failed`, resumable, jobStatus.Running, claimed, 4000, 0, jobStatus.Failed, noRow, 0},
		{`accepted resumable job stale past stale_job is released`, resumable, jobStatus.Accepted, claimed, 60, 0, jobStatus.Accepted, released, 0},
		{`accepted resumable job stale past awol_timeout is failed`, resumable, jobStatus.Accepted, claimed, 4000, 0, jobStatus.Failed, noRow, 0},
		{`running non-resumable job with a fresh heartbeat is left alone`, plain, jobStatus.Running, claimed, 30, 0, jobStatus.Running, claimed, 0},
		{`running non-resumable job stale past stale_job is failed`, plain, jobStatus.Running, claimed, 60, 0, jobStatus.Failed, noRow, 0},
		{`accepted non-resumable job stale past stale_job is failed`, plain, jobStatus.Accepted, claimed, 60, 0, jobStatus.Failed, noRow, 0},
		{`canceling job without an active_jobs row is canceled`, resumable, jobStatus.Canceling, noRow, 0, 0, jobStatus.Canceled, noRow, 0},
		{`canceling released job is canceled`, resumable, jobStatus.Canceling, released, 60, 0, jobStatus.Canceled, noRow, 0},
		{`canceling job with a fresh heartbeat is left to its agent`, resumable, jobStatus.Canceling, claimed, 30, 0, jobStatus.Canceling, claimed, 0},
		{`canceling resumable job stale past stale_job is canceled`, resumable, jobStatus.Canceling, claimed, 60, 0, jobStatus.Canceled, noRow, 0},
		{`canceling non-resumable job stale past stale_job is canceled`, plain, jobStatus.Canceling, claimed, 60, 0, jobStatus.Canceled, noRow, 0},
		{`new job never claimed is left alone`, resumable, jobStatus.New, unclaimed, 0, 0, jobStatus.New, unclaimed, 0},
		{`running job whose Cleanup fails stays held for cleanup`, failing, jobStatus.Running, claimed, 60, 0, jobStatus.Running, cleaning, 1},
		{`canceling job whose Cleanup fails stays held for cleanup`, failing, jobStatus.Canceling, noRow, 0, 0, jobStatus.Canceling, cleaning, 1},
		{`stale cleanup is retried`, failing, jobStatus.Running, cleaning, 60, 1, jobStatus.Running, cleaning, 2},
		{`stale cleanup that succeeds fails the job`, plain, jobStatus.Running, cleaning, 60, 2, jobStatus.Failed, noRow, 0},
		{`fresh cleanup is left to its janitor`, plain, jobStatus.Canceling, cleaning, 5, 1, jobStatus.Canceling, cleaning, 1},
		{`resumable job in cleanup is failed, not released`, resumable, jobStatus.Running, cleaning, 60, 1, jobStatus.Failed, noRow, 0},
		{`running job out of cleanup attempts is failed without Cleanup`, forbidden, jobStatus.Running, cleaning, 60, 3, jobStatus.Failed, noRow, 0},
		{`canceling job out of cleanup attempts is canceled without Cleanup`, forbidden, jobStatus.Canceling, cleaning, 60, 3, jobStatus.Canceled, noRow, 0},
	}

	jobID := func(i int) string { return fmt.Sprintf("janitor-test-%d", i) }
	for i, tt := range tests {
		systemID, err := sess.InsertRow(`insert into jobs (job_command_id, job_cluster_id, job_status_id, job_id, job_name, job_version, username, is_sync)
			select cm.system_command_id, cl.system_cluster_id, $3, $4, 'test', '1', 'test', false
			from commands cm, clusters cl where cm.command_id = $1 and cl.cluster_id = $2
			returning system_job_id`, tt.command, clusterID, tt.status, jobID(i))
		if err != nil {
			t.Fatal(err)
		}
		switch tt.lease {
		case claimed:
			mustExec(t, sess, `insert into active_jobs (system_job_id, agent_name, last_heartbeat) values ($1, 'agent', extract(epoch from now())::int - $2::int)`, systemID, tt.heartbeatAge)
		case released:
			mustExec(t, sess, `insert into active_jobs (system_job_id, last_heartbeat) values ($1, extract(epoch from now())::int - $2::int)`, systemID, tt.heartbeatAge)
		case unclaimed:
			mustExec(t, sess, `insert into active_jobs (system_job_id) values ($1)`, systemID)
		case cleaning:
			mustExec(t, sess, `insert into active_jobs (system_job_id, agent_name, last_heartbeat, routine_type_id, attempt_count) values ($1, $2, extract(epoch from now())::int - $3::int, 2, $4)`, systemID, otherJanitor, tt.heartbeatAge, tt.attempts)
		}
	}

	handlers := map[string]plugin.Handler{resumable: resumer{}, plain: handler{}, failing: failingCleanup{}, forbidden: forbiddenCleanup{t: t}}
	j := &Janitor{StaleJob: 45, AWOLTimeout: 3600, commandHandlers: handlers, agentName: thisJanitor}
	// the worker loops without sleeping while it finds jobs, so every job it finds must be acted on
	for pass := 0; ; pass++ {
		if pass == 20 {
			t.Fatal("janitor keeps finding jobs it already acted on")
		}
		jobs, found, err := j.claim(sess)
		if err != nil {
			t.Fatal(err)
		}
		if !found {
			break
		}
		if err := j.finalize(sess, j.cleanupAll(jobs)); err != nil {
			t.Fatal(err)
		}
	}

	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, lease, attempts := jobState(t, sess, jobID(i))
			if status != tt.wantStatus || lease != tt.wantLease || (lease == cleaning && attempts != tt.wantAttempts) {
				t.Errorf("got status %v, lease %s, attempts %d; want status %v, lease %s, attempts %d", status, lease, attempts, tt.wantStatus, tt.wantLease, tt.wantAttempts)
			}
		})
	}

}

// jobState returns a job's status and the state of its active_jobs row, with its cleanup attempts.
func jobState(t *testing.T, sess *database.Session, jobID string) (status jobStatus.Status, lease string, attempts int) {

	t.Helper()

	row, err := sess.QueryRow(`select j.job_status_id, aj.system_job_id is not null, aj.agent_name is not null, aj.last_heartbeat is not null, coalesce(aj.routine_type_id, 0), coalesce(aj.attempt_count, 0)
		from jobs j left join active_jobs aj on aj.system_job_id = j.system_job_id
		where j.job_id = $1`, jobID)
	if err != nil {
		t.Fatal(err)
	}
	var hasRow, hasAgent, hasHeartbeat bool
	var routine int
	if err := row.Scan(&status, &hasRow, &hasAgent, &hasHeartbeat, &routine, &attempts); err != nil {
		t.Fatal(err)
	}

	switch {
	case hasRow && routine == routineCleanup:
		lease = cleaning
	case hasRow && hasAgent:
		lease = claimed
	case hasRow && hasHeartbeat:
		lease = released
	case hasRow:
		lease = unclaimed
	default:
		lease = noRow
	}

	return status, lease, attempts

}

// finalize ends only jobs the janitor still holds, from their status at that moment.
func TestFinalize(t *testing.T) {

	sess, err := testdb.Open(t).NewSession(true)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	const command = `janitor-test-finalize`
	mustExec(t, sess, `insert into commands (command_status_id, command_id, command_name, command_version, command_plugin, username, is_sync) values (1, $1, $1, '1', 'test', 'test', false)`, command)
	mustExec(t, sess, `insert into clusters (cluster_status_id, cluster_id, cluster_name, cluster_version, username) values (1, $1, $1, '1', 'test')`, command)

	tests := []struct {
		name       string
		status     jobStatus.Status // when finalize runs
		holder     string           // agent name on the job's CLEANUP row; empty for no row
		wantStatus jobStatus.Status
		wantLease  string
	}{
		{`running job is failed`, jobStatus.Running, thisJanitor, jobStatus.Failed, noRow},
		{`job canceled while it was cleaned up is canceled`, jobStatus.Canceling, thisJanitor, jobStatus.Canceled, noRow},
		{`job its agent finished meanwhile is left alone`, jobStatus.Succeeded, ``, jobStatus.Succeeded, noRow},
		{`job another janitor took over is left alone`, jobStatus.Running, otherJanitor, jobStatus.Running, cleaning},
	}

	j := &Janitor{agentName: thisJanitor}
	jobID := func(i int) string { return fmt.Sprintf("janitor-test-finalize-%d", i) }
	jobs := make([]*reapJob, 0, len(tests))
	for i, tt := range tests {
		systemID, err := sess.InsertRow(`insert into jobs (job_command_id, job_cluster_id, job_status_id, job_id, job_name, job_version, username, is_sync)
			select cm.system_command_id, cl.system_cluster_id, $2, $3, 'test', '1', 'test', false
			from commands cm, clusters cl where cm.command_id = $1 and cl.cluster_id = $1
			returning system_job_id`, command, tt.status, jobID(i))
		if err != nil {
			t.Fatal(err)
		}
		if tt.holder != `` {
			mustExec(t, sess, `insert into active_jobs (system_job_id, agent_name, last_heartbeat, routine_type_id, attempt_count) values ($1, $2, extract(epoch from now())::int, 2, 1)`, systemID, tt.holder)
		}
		jb := &reapJob{Job: &job.Job{}}
		jb.SystemID, jb.ID = systemID, jobID(i)
		jobs = append(jobs, jb)
	}

	if err := j.finalize(sess, jobs); err != nil {
		t.Fatal(err)
	}

	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, lease, _ := jobState(t, sess, jobID(i))
			if status != tt.wantStatus || lease != tt.wantLease {
				t.Errorf("got status %v, lease %s; want status %v, lease %s", status, lease, tt.wantStatus, tt.wantLease)
			}
		})
	}

}

func mustExec(t *testing.T, sess *database.Session, query string, args ...any) {
	t.Helper()
	if _, err := sess.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}
