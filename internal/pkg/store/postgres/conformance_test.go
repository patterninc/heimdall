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
		db := testDatabase(t)
		return New(db), fixtures{db}
	})
}

// testDatabase is the test database, on a pool of its own that closes when t ends: Postgres takes only
// so many connections, and the suite opens a pool per test.
func testDatabase(t *testing.T) *Database {
	t.Helper()
	db := &Database{ConnectionString: testdb.DSN(t)}
	t.Cleanup(func() {
		if pool, err := db.conn(); err == nil {
			pool.Close()
		}
	})
	return db
}

// fixtures reads and sets what the store has no method for, in SQL: a job's active_jobs row, its
// timestamps and its row lock.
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
	query, args := leaseUpdate(t, systemJobID, l)
	if n := f.exec(t, query, args...); n == 0 && l.State != storetest.NoLease {
		t.Fatalf("no row to update for job %d", systemJobID)
	}
}

// leaseUpdate is the statement that puts a job's active_jobs row in l's state.
func leaseUpdate(t *testing.T, systemJobID int64, l storetest.Lease) (string, []any) {
	t.Helper()
	age := int(l.HeartbeatAge / time.Second)
	switch l.State {
	case storetest.NoLease:
		return `delete from active_jobs where system_job_id = $1`, []any{systemJobID}
	case storetest.Unclaimed:
		return `update active_jobs set agent_name = null, last_heartbeat = null, routine_type_id = 1, attempt_count = 0 where system_job_id = $1`, []any{systemJobID}
	case storetest.Claimed:
		return `update active_jobs set agent_name = $2, last_heartbeat = extract(epoch from now())::int - $3::int, routine_type_id = 1, attempt_count = 0 where system_job_id = $1`, []any{systemJobID, l.Agent, age}
	case storetest.Released:
		return `update active_jobs set agent_name = null, last_heartbeat = extract(epoch from now())::int - $2::int, routine_type_id = 1 where system_job_id = $1`, []any{systemJobID, age}
	case storetest.Cleaning:
		return `update active_jobs set agent_name = $2, last_heartbeat = extract(epoch from now())::int - $3::int, routine_type_id = 2, attempt_count = $4 where system_job_id = $1`, []any{systemJobID, l.Agent, age, l.Attempts}
	}
	t.Fatalf("unknown lease state %q", l.State)
	return ``, nil
}

// LockJob locks the job's row in a transaction of its own, as the janitor's pick does.
func (f fixtures) LockJob(t *testing.T, systemJobID int64) func(storetest.Lease) {
	t.Helper()
	sess, err := f.db.NewSession(true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() }) // rolls back unless committed
	if err := lockJob(sess, systemJobID); err != nil {
		t.Fatal(err)
	}

	return func(l storetest.Lease) {
		t.Helper()
		f.waitBlockedBy(t, sess)
		query, args := leaseUpdate(t, systemJobID, l)
		if n, err := sess.Exec(query, args...); err != nil {
			t.Fatalf("change lease: %v", err)
		} else if n == 0 && l.State != storetest.NoLease {
			t.Fatalf("no row to update for job %d", systemJobID)
		}
		if err := sess.Commit(); err != nil {
			t.Fatalf("commit: %v", err)
		}
	}
}

// waitBlockedBy waits until another session waits on a lock that sess holds.
func (f fixtures) waitBlockedBy(t *testing.T, sess *Session) {
	t.Helper()
	row, err := sess.QueryRow(`select pg_backend_pid()`)
	if err != nil {
		t.Fatal(err)
	}
	var pid int
	if err := row.Scan(&pid); err != nil {
		t.Fatal(err)
	}
	watch, err := f.db.NewSession(false)
	if err != nil {
		t.Fatal(err)
	}
	defer watch.Close()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		row, err := watch.QueryRow(`select count(*) from pg_stat_activity where $1 = any(pg_blocking_pids(pid))`, pid)
		if err != nil {
			t.Fatal(err)
		}
		var waiting int
		if err := row.Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			return
		}
	}
	t.Fatal("no store call waited on the lock")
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
