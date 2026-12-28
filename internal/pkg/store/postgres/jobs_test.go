package postgres

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/babourine/x/pkg/set"

	"github.com/patterninc/heimdall/pkg/object"
	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/command"
	"github.com/patterninc/heimdall/pkg/object/job"
	jobStatus "github.com/patterninc/heimdall/pkg/object/job/status"
	"github.com/patterninc/heimdall/pkg/object/status"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// The store's behaviour is tested by the conformance suite (conformance_test.go). These tests
// cover what is Postgres's own: the tag tables.

// jobFixture is a store with a command and a cluster for jobs to point at. db is the store's
// database, for checks the store has no method for.
type jobFixture struct {
	db               *Database
	jobs             plugin.JobStore
	command, cluster string
}

func newJobFixture(t *testing.T) *jobFixture {
	t.Helper()
	ctx := context.Background()
	db := testDatabase(t)
	s := New(db)
	f := &jobFixture{db: db, jobs: s.Jobs(), command: uniqueID(`cmd`), cluster: uniqueID(`cl`)}
	// tags as heimdall always sends them: it validates routing before it reconciles
	c := &command.Command{Object: object.Object{ID: f.command, Name: f.command, Version: `1`, User: `alice`, Tags: set.New([]string{`type:shell`})},
		Status: status.Active, Plugin: `shell`, ClusterTags: set.New([]string{`type:local`})}
	if err := s.Commands().Reconcile(ctx, []*command.Command{c}); err != nil {
		t.Fatal(err)
	}
	cl := &cluster.Cluster{Object: object.Object{ID: f.cluster, Name: f.cluster, Version: `1`, User: `alice`, Tags: set.New([]string{`type:local`})}, Status: status.Active}
	if err := s.Clusters().Reconcile(ctx, []*cluster.Cluster{cl}); err != nil {
		t.Fatal(err)
	}
	return f
}

// newJob builds an async job, tagged team:a.
func (f *jobFixture) newJob(id string) *job.Job {
	return &job.Job{
		Object:          object.Object{ID: id, Name: id, Version: `1`, User: `alice`, Tags: set.New([]string{`team:a`})},
		Status:          jobStatus.Running,
		CommandCriteria: set.New([]string{`type:shell`}),
		ClusterCriteria: set.New([]string{`type:local`}),
	}
}

// insert stores a new async job, tagged team:a, and returns it with its system id.
func (f *jobFixture) insert(t *testing.T, id string) *job.Job {
	t.Helper()
	j := f.newJob(id)
	if err := f.jobs.Insert(context.Background(), j, f.command, f.cluster); err != nil {
		t.Fatal(err)
	}
	return j
}

// count returns a job's rows in table.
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

// A job can't slip onto the queue while its command or cluster is being drained: Insert waits for the
// status change to commit, then sees it and refuses the job.
func TestInsertWaitsForStatusChange(t *testing.T) {

	tests := []struct {
		name, drain string
		id          func(f *jobFixture) string
	}{
		{`command`, `update commands set command_status_id = 2 where command_id = $1`, func(f *jobFixture) string { return f.command }},
		{`cluster`, `update clusters set cluster_status_id = 2 where cluster_id = $1`, func(f *jobFixture) string { return f.cluster }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newJobFixture(t)
			sess, err := f.db.NewSession(true)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { sess.Close() }) // rolls back unless committed
			if _, err := sess.Exec(tt.drain, tt.id(f)); err != nil {
				t.Fatal(err)
			}

			id := uniqueID(`race`)
			inserted := make(chan error, 1)
			go func() {
				inserted <- f.jobs.Insert(context.Background(), f.newJob(id), f.command, f.cluster)
			}()

			fixtures{f.db}.waitBlockedBy(t, sess)
			if err := sess.Commit(); err != nil {
				t.Fatal(err)
			}
			if err := <-inserted; !errors.Is(err, plugin.ErrNotFound) {
				t.Errorf("insert: got %v, want %v", err, plugin.ErrNotFound)
			}
			if _, err := f.jobs.Get(context.Background(), id); !errors.Is(err, plugin.ErrNotFound) {
				t.Errorf("get after a refused insert: got %v, want %v", err, plugin.ErrNotFound)
			}
		})
	}

}

// A job is claimed while another job of the same command and cluster is being inserted: the insert
// share-locks their rows, and a claim that locked them too would skip every job they have.
func TestClaimDuringInsert(t *testing.T) {
	f := newJobFixture(t)
	j := f.insert(t, uniqueID(`claim`))
	t.Cleanup(func() { f.exec(t, `delete from active_jobs where system_job_id = $1`, j.SystemID) })

	sess, err := f.db.NewSession(true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	if _, err := sess.InsertRow(queryJobInsert, f.cluster, f.command, jobStatus.New, uniqueID(`open`), `open`, `1`, ``, ``, ``, `alice`, false, false, ``); err != nil {
		t.Fatal(err)
	}

	claimed, err := f.jobs.Claim(context.Background(), uniqueID(`agent`), 10_000)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(claimed, func(c *job.Job) bool { return c.ID == j.ID }) {
		t.Errorf("claimed %d jobs, the queued one not among them", len(claimed))
	}
}

// DeleteFinished deletes a job's tags and criteria with it.
func TestDeleteFinishedDeletesTags(t *testing.T) {
	f := newJobFixture(t)
	j := f.insert(t, uniqueID(`retention`))
	f.exec(t, `update jobs set job_status_id = $2, updated_at = $3 where system_job_id = $1`, j.SystemID, jobStatus.Succeeded, time.Now().AddDate(0, 0, -40).Unix())

	if err := f.jobs.DeleteFinished(context.Background(), time.Now().AddDate(0, 0, -30)); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{`jobs`, `job_tags`, `job_cluster_tags`, `job_command_tags`} {
		if n := f.count(t, table, j.SystemID); n != 0 {
			t.Errorf("%d rows left in %s, want none", n, table)
		}
	}
}

func (f *jobFixture) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	sess, err := f.db.NewSession(false)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if _, err := sess.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}
