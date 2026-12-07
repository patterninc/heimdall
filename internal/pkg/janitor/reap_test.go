package janitor

import (
	"context"
	"testing"
	"time"

	"github.com/patterninc/heimdall/internal/pkg/database"
	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/plugin"
	"github.com/patterninc/heimdall/test/pkg/testdb"
)

// blockingCleanup is a command plugin whose Cleanup blocks until the test releases it, standing in
// for a slow remote call (stopping ECS tasks, for example).
type blockingCleanup struct {
	handler
	started chan struct{}
	release chan struct{}
}

func (b blockingCleanup) Cleanup(context.Context, string, *cluster.Cluster) error {
	b.started <- struct{}{}
	<-b.release
	return nil
}

// reapFixture commits one command, one cluster and one RUNNING job whose agent stopped heartbeating
// a minute ago, so the janitor reaps it. The rows are committed because the test writes to them
// from a second connection; they're deleted when the test ends.
func reapFixture(t *testing.T, db *database.Database, name string) (systemJobID int64) {
	t.Helper()

	sess, err := db.NewSession(false)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	mustExec(t, sess, `insert into commands (command_status_id, command_id, command_name, command_version, command_plugin, username, is_sync) values (1, $1, $1, '1', 'test', 'test', false)`, name)
	mustExec(t, sess, `insert into clusters (cluster_status_id, cluster_id, cluster_name, cluster_version, username) values (1, $1, $1, '1', 'test')`, name)
	systemJobID, err = sess.InsertRow(`insert into jobs (job_command_id, job_cluster_id, job_status_id, job_id, job_name, job_version, username, is_sync)
		select cm.system_command_id, cl.system_cluster_id, 3, $3, 'test', '1', 'test', false
		from commands cm, clusters cl where cm.command_id = $1 and cl.cluster_id = $2
		returning system_job_id`, name, name, name)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, sess, `insert into active_jobs (system_job_id, agent_name, last_heartbeat) values ($1, 'agent', extract(epoch from now())::int - 60)`, systemJobID)

	t.Cleanup(func() {
		sess, err := db.NewSession(false)
		if err != nil {
			t.Error(err)
			return
		}
		defer sess.Close()
		for _, q := range []string{
			`delete from active_jobs where system_job_id = $1`,
			`delete from jobs where system_job_id = $1`,
		} {
			if _, err := sess.Exec(q, systemJobID); err != nil {
				t.Error(err)
			}
		}
		for _, q := range []string{`delete from commands where command_id = $1`, `delete from clusters where cluster_id = $1`} {
			if _, err := sess.Exec(q, name); err != nil {
				t.Error(err)
			}
		}
	})

	return systemJobID

}

// WHAT: the janitor holds no transaction while a plugin's Cleanup runs. It claims jobs in a short
// transaction (active_jobs.routine_type_id = CLEANUP, owned and heartbeated by the janitor), runs
// Cleanup with a deadline and no transaction open, then finalizes in a second short transaction
// only the jobs it still owns.
//
// WHY: today worker() locks the jobs (`for update`), runs every Cleanup (remote calls) and only
// then commits. While Cleanup runs, every write to those jobs waits: a user cancelling, an agent
// heartbeating or reporting its result. A Cleanup that hangs holds the locks, a connection and
// vacuum back forever, and stops all reaping and purging, since they share the janitor's loop.
func TestWantReapHoldsNoTransactionDuringCleanup(t *testing.T) {
	t.Skip("want: writes to a job aren't blocked while its plugin cleans up")

	db := testdb.Open(t)
	const name = `janitor-want-reap`
	systemJobID := reapFixture(t, db, name)

	cleanup := blockingCleanup{started: make(chan struct{}, 1), release: make(chan struct{})}
	j := &Janitor{db: db, StaleJob: 45, AWOLTimeout: 3600, commandHandlers: map[string]plugin.Handler{name: cleanup}}

	reaped := make(chan bool)
	go func() { reaped <- j.worker() }()

	select {
	case <-cleanup.started:
	case <-time.After(10 * time.Second):
		close(cleanup.release)
		t.Fatal("the janitor didn't reap the stale job")
	}

	// any write to the job while its Cleanup runs: here, the update a status change makes
	written := make(chan error, 1)
	go func() {
		sess, err := db.NewSession(false)
		if err != nil {
			written <- err
			return
		}
		defer sess.Close()
		_, err = sess.Exec(`update jobs set updated_at = extract(epoch from now())::int where system_job_id = $1`, systemJobID)
		written <- err
	}()

	blocked := false
	select {
	case err := <-written:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(time.Second):
		blocked = true
		t.Error("a write to the job waited for its plugin's Cleanup to finish")
	}

	close(cleanup.release)
	if !<-reaped {
		t.Error("the janitor didn't finish reaping")
	}
	if blocked {
		if err := <-written; err != nil {
			t.Error(err)
		}
	}

}
