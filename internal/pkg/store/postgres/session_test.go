package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/patterninc/heimdall/test/pkg/testdb"
)

// A session's queries stop when its context is done, so a caller that gives up (a client that
// disconnects, say) doesn't leave its query running.
func TestSessionStopsWithItsContext(t *testing.T) {

	ctx, cancel := context.WithCancel(context.Background())
	sess, err := (&Database{ConnectionString: testdb.DSN(t)}).NewSessionContext(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	cancel()
	if _, err := sess.Exec(`select 1`); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v, want %v", err, context.Canceled)
	}

}

// Exec reports the rows it affected inside a transaction too, so a caller can tell an update that
// matched nothing from one that did.
func TestExecCountsRowsInTransaction(t *testing.T) {

	sess, err := (&Database{ConnectionString: testdb.DSN(t)}).NewSession(true) // rolled back on Close
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	if _, err := sess.Exec(`create temporary table exec_count (n int) on commit drop`); err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Exec(`insert into exec_count values (1), (2), (3)`); err != nil {
		t.Fatal(err)
	}

	got, err := sess.Exec(`update exec_count set n = n + 1 where n > 1`)
	if err != nil {
		t.Fatal(err)
	}
	if got != 2 {
		t.Errorf("rows affected = %d, want 2", got)
	}

}
