package postgres

import (
	"database/sql"
	"errors"
	"testing"
	"time"

	jobStatus "github.com/patterninc/heimdall/pkg/object/job/status"
	"github.com/patterninc/heimdall/pkg/plugin"
	"github.com/patterninc/heimdall/test/pkg/storetest"
	"github.com/patterninc/heimdall/test/pkg/testdb"
)

// TestConformance runs the store conformance suite against Postgres.
func TestConformance(t *testing.T) {
	storetest.Run(t, func(t *testing.T) (plugin.Storer, storetest.Fixtures) {
		db := &Database{ConnectionString: testdb.DSN(t)}
		return New(db), fixtures{db}
	})
}

// fixtures reads and sets what the store has no method for, in SQL: a job's active_jobs row and
// its timestamps.
type fixtures struct {
	db *Database
}

func (f fixtures) Lease(t *testing.T, systemJobID int64) storetest.Lease {
	t.Helper()
	sess, err := f.db.NewSession(false)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	row, err := sess.QueryRow(`select coalesce(agent_name, ''), extract(epoch from now())::int - last_heartbeat, routine_type_id, attempt_count from active_jobs where system_job_id = $1`, systemJobID)
	if err != nil {
		t.Fatal(err)
	}
	var agent string
	var heartbeatAge *int
	var routine, attempts int
	if err := row.Scan(&agent, &heartbeatAge, &routine, &attempts); errors.Is(err, sql.ErrNoRows) {
		return storetest.Lease{State: storetest.NoLease}
	} else if err != nil {
		t.Fatal(err)
	}

	l := storetest.Lease{Agent: agent, Attempts: attempts}
	if heartbeatAge != nil {
		l.HeartbeatAge = time.Duration(*heartbeatAge) * time.Second
	}
	switch {
	case routine == routineCleanup:
		l.State = storetest.Cleaning
	case agent != ``:
		l.State = storetest.Claimed
	case heartbeatAge != nil:
		l.State = storetest.Released
	default:
		l.State = storetest.Unclaimed
	}
	return l
}

func (f fixtures) SetLease(t *testing.T, systemJobID int64, l storetest.Lease) {
	t.Helper()
	age := int(l.HeartbeatAge / time.Second)
	switch l.State {
	case storetest.NoLease:
		f.exec(t, `delete from active_jobs where system_job_id = $1`, systemJobID)
	case storetest.Unclaimed:
		f.mustUpdate(t, `update active_jobs set agent_name = null, last_heartbeat = null, routine_type_id = 1, attempt_count = 0 where system_job_id = $1`, systemJobID)
	case storetest.Claimed:
		f.mustUpdate(t, `update active_jobs set agent_name = $2, last_heartbeat = extract(epoch from now())::int - $3::int, routine_type_id = 1, attempt_count = 0 where system_job_id = $1`, systemJobID, l.Agent, age)
	case storetest.Released:
		f.mustUpdate(t, `update active_jobs set agent_name = null, last_heartbeat = extract(epoch from now())::int - $2::int, routine_type_id = 1 where system_job_id = $1`, systemJobID, age)
	case storetest.Cleaning:
		f.mustUpdate(t, `update active_jobs set agent_name = $2, last_heartbeat = extract(epoch from now())::int - $3::int, routine_type_id = 2, attempt_count = $4 where system_job_id = $1`, systemJobID, l.Agent, age, l.Attempts)
	default:
		t.Fatalf("unknown lease state %q", l.State)
	}
}

func (f fixtures) SetCreatedAt(t *testing.T, systemJobID int64, at time.Time) {
	t.Helper()
	f.mustUpdate(t, `update jobs set created_at = $2 where system_job_id = $1`, systemJobID, at.Unix())
}

func (f fixtures) SetUpdated(t *testing.T, systemJobID int64, s jobStatus.Status, at time.Time) {
	t.Helper()
	f.mustUpdate(t, `update jobs set job_status_id = $2, updated_at = $3 where system_job_id = $1`, systemJobID, s, at.Unix())
}

// exec runs a statement and returns the rows it affected.
func (f fixtures) exec(t *testing.T, query string, args ...any) int64 {
	t.Helper()
	sess, err := f.db.NewSession(false)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	n, err := sess.Exec(query, args...)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// mustUpdate runs an update that must change a row: a fixture for a job that isn't there is a
// broken test.
func (f fixtures) mustUpdate(t *testing.T, query string, args ...any) {
	t.Helper()
	if f.exec(t, query, args...) == 0 {
		t.Fatalf("no row to update for job %v", args[0])
	}
}
