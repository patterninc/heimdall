package janitor

import (
	"fmt"
	"testing"

	"github.com/patterninc/heimdall/internal/pkg/database"
	jobStatus "github.com/patterninc/heimdall/pkg/object/job/status"
	"github.com/patterninc/heimdall/test/pkg/testdb"
)

// jobTagTables hold a job's tags; retention deletes a job's rows from all of them along with the job.
var jobTagTables = []string{`job_tags`, `job_cluster_tags`, `job_command_tags`}

// TestCleanupFinishedJobs runs retention against committed rows. It deletes a job, with its tags, only
// once the job has finished (failed, killed, succeeded or canceled) and hasn't changed for
// finished_job_retention_days. Jobs that haven't finished are never deleted, however old.
// It runs under `make test-integration` (see testdb).
func TestCleanupFinishedJobs(t *testing.T) {

	db := testdb.Open(t)
	const (
		name          = `janitor-test-retention`
		retentionDays = 30
		day           = 24 * 60 * 60
	)

	// rows are inserted in this order, so system_job_id grows down the table; the last row is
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

	jobID := func(i int) string { return fmt.Sprintf("%s-%d", name, i) }
	systemIDs := retentionFixture(t, db, name, len(tests))

	sess, err := db.NewSession(false)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	for i, tt := range tests {
		mustExec(t, sess, `update jobs set job_status_id = $2, updated_at = extract(epoch from now())::int - $3::int where system_job_id = $1`,
			systemIDs[i], tt.status, tt.ageDays*day)
	}

	j := &Janitor{db: db, FinishedJobRetentionDays: retentionDays}
	if err := j.cleanupFinishedJobs(); err != nil {
		t.Fatal(err)
	}

	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, table := range append([]string{`jobs`}, jobTagTables...) {
				row, err := sess.QueryRow(`select count(*) from `+table+` where system_job_id = $1`, systemIDs[i])
				if err != nil {
					t.Fatal(err)
				}
				var count int
				if err := row.Scan(&count); err != nil {
					t.Fatal(err)
				}
				if deleted := count == 0; deleted != tt.wantDeleted {
					t.Errorf("job %s: rows in %s deleted = %v, want %v", jobID(i), table, deleted, tt.wantDeleted)
				}
			}
		})
	}

}

// retentionFixture commits one command, one cluster and n RUNNING jobs, each with one row in every
// tag table, and returns the jobs' system IDs in insert order. The rows are committed because
// retention runs in its own session; whatever retention leaves is deleted when the test ends.
func retentionFixture(t *testing.T, db *database.Database, name string, n int) []int64 {

	t.Helper()

	sess, err := db.NewSession(false)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	systemIDs := make([]int64, 0, n)
	t.Cleanup(func() {
		sess, err := db.NewSession(false)
		if err != nil {
			t.Error(err)
			return
		}
		defer sess.Close()
		for _, id := range systemIDs {
			for _, table := range append(jobTagTables, `jobs`) {
				if _, err := sess.Exec(`delete from `+table+` where system_job_id = $1`, id); err != nil {
					t.Error(err)
				}
			}
		}
		for _, q := range []string{`delete from commands where command_id = $1`, `delete from clusters where cluster_id = $1`} {
			if _, err := sess.Exec(q, name); err != nil {
				t.Error(err)
			}
		}
	})

	mustExec(t, sess, `insert into commands (command_status_id, command_id, command_name, command_version, command_plugin, username, is_sync) values (1, $1, $1, '1', 'test', 'test', false)`, name)
	mustExec(t, sess, `insert into clusters (cluster_status_id, cluster_id, cluster_name, cluster_version, username) values (1, $1, $1, '1', 'test')`, name)
	for i := range n {
		jobID := fmt.Sprintf("%s-%d", name, i)
		systemID, err := sess.InsertRow(`insert into jobs (job_command_id, job_cluster_id, job_status_id, job_id, job_name, job_version, username, is_sync)
			select cm.system_command_id, cl.system_cluster_id, 3, $2, 'test', '1', 'test', false
			from commands cm, clusters cl where cm.command_id = $1 and cl.cluster_id = $1
			returning system_job_id`, name, jobID)
		if err != nil {
			t.Fatal(err)
		}
		systemIDs = append(systemIDs, systemID)
		mustExec(t, sess, `insert into job_tags (system_job_id, job_tag) values ($1, $2)`, systemID, jobID)
		mustExec(t, sess, `insert into job_cluster_tags (system_job_id, cluster_tag) values ($1, $2)`, systemID, jobID)
		mustExec(t, sess, `insert into job_command_tags (system_job_id, command_tag) values ($1, $2)`, systemID, jobID)
	}

	return systemIDs

}
