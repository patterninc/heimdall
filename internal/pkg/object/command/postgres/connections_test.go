package postgres

import (
	"context"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	pg "github.com/patterninc/heimdall/internal/pkg/store/postgres"
	heimdallContext "github.com/patterninc/heimdall/pkg/context"
	"github.com/patterninc/heimdall/pkg/object"
	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/job"
	"github.com/patterninc/heimdall/test/pkg/testdb"
)

// TestClosesItsConnections runs every path that opens a connection, several times, against the
// test database, then checks that none of the plugin's connections is still open. The plugin opens
// a new pool for each job and health check; one it doesn't close keeps idle connections open on
// the user's server.
func TestClosesItsConnections(t *testing.T) {

	db := &pg.Database{ConnectionString: testdb.DSN(t)}
	appName := fmt.Sprintf("heimdall-test-%d", time.Now().UnixNano())
	c := &cluster.Cluster{Object: object.Object{Context: &heimdallContext.Context{
		`connection_string`: withApplicationName(db.ConnectionString, appName),
	}}}
	p := newCommandContext()
	ctx := context.Background()

	runs := []struct {
		name string
		run  func() error
	}{
		{`health check`, func() error { return p.HealthCheck(ctx, c) }},
		{`query with result`, func() error {
			return p.StreamResult(ctx, io.Discard, nil, newJob(`select 1`, true), c)
		}},
		{`queries without result`, func() error {
			return p.StreamResult(ctx, io.Discard, nil, newJob(`select 1; select 2`, false), c)
		}},
	}
	for _, r := range runs {
		for range 3 {
			if err := r.run(); err != nil {
				t.Fatalf("%s: %v", r.name, err)
			}
		}
	}

	// A closed connection's server process exits a moment after the client hangs up.
	sess, err := db.NewSession(false)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	var open int
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		row, err := sess.QueryRow(`select count(*) from pg_stat_activity where application_name = $1`, appName)
		if err != nil {
			t.Fatal(err)
		}
		if err := row.Scan(&open); err != nil {
			t.Fatal(err)
		}
		if open == 0 || time.Now().After(deadline) {
			break
		}
	}
	if open != 0 {
		t.Errorf("%d of the plugin's connections are still open", open)
	}

}

func newJob(query string, returnResult bool) *job.Job {
	return &job.Job{Object: object.Object{ID: `j1`, Context: &heimdallContext.Context{
		`query`:         query,
		`return_result`: returnResult,
	}}}
}

// withApplicationName tags a connection string so its connections can be found in pg_stat_activity.
func withApplicationName(dsn, name string) string {
	switch {
	case !strings.Contains(dsn, `://`):
		return dsn + ` application_name=` + name
	case strings.Contains(dsn, `?`):
		return dsn + `&application_name=` + name
	default:
		return dsn + `?application_name=` + name
	}
}
