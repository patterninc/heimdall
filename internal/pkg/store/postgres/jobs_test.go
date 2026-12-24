package postgres

import (
	"context"
	"fmt"
	"strings"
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
	"github.com/patterninc/heimdall/test/pkg/testdb"
)

// The store's behaviour is tested by the conformance suite (conformance_test.go). These tests
// cover what is Postgres's own: column limits, the page cap, and the tag tables.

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
	db := &Database{ConnectionString: testdb.DSN(t)}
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

// insert stores a new async job, tagged team:a, and returns it with its system id.
func (f *jobFixture) insert(t *testing.T, id string) *job.Job {
	t.Helper()
	j := &job.Job{
		Object:          object.Object{ID: id, Name: id, Version: `1`, User: `alice`, Tags: set.New([]string{`team:a`})},
		Status:          jobStatus.Running,
		CommandCriteria: set.New([]string{`type:shell`}),
		ClusterCriteria: set.New([]string{`type:local`}),
	}
	if err := f.jobs.Insert(context.Background(), j, f.command, f.cluster); err != nil {
		t.Fatal(err)
	}
	return j
}

// hold makes agent the holder of a queued job's run claim, as Claim would.
func (f *jobFixture) hold(t *testing.T, systemID int64, agent string) {
	t.Helper()
	sess, err := f.db.NewSession(false)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if _, err := sess.Exec(`update active_jobs set agent_name = $2, last_heartbeat = extract(epoch from now())::int, routine_type_id = 1 where system_job_id = $1`, systemID, agent); err != nil {
		t.Fatal(err)
	}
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

// Finish cuts a job's error to the column's 1024 characters rather than failing.
func TestJobFinishCutsLongErrors(t *testing.T) {
	f := newJobFixture(t)
	j := f.insert(t, uniqueID(`job`))
	f.hold(t, j.SystemID, `agent-a`)
	j.Status, j.Error = jobStatus.Failed, strings.Repeat(`e`, 2000)
	if err := f.jobs.Finish(context.Background(), `agent-a`, j); err != nil {
		t.Fatal(err)
	}
	got, err := f.jobs.Get(context.Background(), j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Error != strings.Repeat(`e`, 1024) {
		t.Errorf("error of %d chars, want 1024", len(got.Error))
	}
}

// A page holds at most maxJobsPage jobs, whatever the query asks for.
func TestJobListCapsThePage(t *testing.T) {
	f := newJobFixture(t)
	prefix := uniqueID(`cap`)
	for i := range maxJobsPage + 1 {
		f.insert(t, fmt.Sprintf("%s-%03d", prefix, i))
	}
	for _, limit := range []int{0, -1, maxJobsPage + 50} {
		page, err := f.jobs.List(context.Background(), plugin.JobsQuery{Name: prefix + `-%`, Limit: limit})
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Jobs) != maxJobsPage || page.Next == `` {
			t.Errorf("limit %d: %d jobs, next %q; want %d and a cursor", limit, len(page.Jobs), page.Next, maxJobsPage)
		}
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
