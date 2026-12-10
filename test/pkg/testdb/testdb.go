// Package testdb gives tests a Postgres database with the heimdall schema deployed, as a
// connection string. It imports no heimdall package, so any package's tests can use it, including
// the Postgres store's own.
//
// Tests that use it are skipped unless HEIMDALL_TEST_DATABASE holds a connection string.
// `make test-integration` sets it to a throwaway database that is recreated on every run.
//
// Each test binary (one per package) gets its own Postgres schema in that database, so packages
// that run at the same time never see each other's rows. Tests in one package share theirs.
package testdb

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/lib/pq"
)

// envVar holds the connection string of the test database.
const envVar = `HEIMDALL_TEST_DATABASE`

var (
	deployOnce sync.Once
	deployed   string // the connection string of this binary's schema, once deployed
	deployErr  error
)

// DSN returns the connection string of the test database, deploying the schema on the first call
// in this test binary. It skips the test when HEIMDALL_TEST_DATABASE is not set.
func DSN(t *testing.T) string {

	t.Helper()

	connectionString := os.Getenv(envVar)
	if connectionString == `` {
		t.Skipf("%s is not set (run `make test-integration`)", envVar)
	}

	deployOnce.Do(func() { deployed, deployErr = openSchema(connectionString) })
	if deployErr != nil {
		t.Fatalf("deploy schema: %v", deployErr)
	}

	return deployed

}

// openSchema creates a schema of its own for this test binary, deploys heimdall into it, and
// returns the connection string that uses it.
func openSchema(connectionString string) (string, error) {

	schema := fmt.Sprintf("test_%d_%d", os.Getpid(), time.Now().UnixNano())

	pool, err := sql.Open(`postgres`, connectionString)
	if err != nil {
		return ``, err
	}
	defer pool.Close()
	if _, err := pool.Exec(`create schema ` + schema); err != nil {
		return ``, fmt.Errorf("create schema %s: %w", schema, err)
	}

	dsn := withSearchPath(connectionString, schema)
	if err := deploySchema(dsn); err != nil {
		return ``, err
	}
	return dsn, nil

}

// withSearchPath adds search_path to a connection string, as a URL or as key=value pairs. lib/pq
// sends the setting to the server when it connects, so every query resolves names in the schema.
func withSearchPath(connectionString, schema string) string {
	switch {
	case strings.Contains(connectionString, `://`) && strings.Contains(connectionString, `?`):
		return connectionString + `&search_path=` + schema
	case strings.Contains(connectionString, `://`):
		return connectionString + `?search_path=` + schema
	default:
		return connectionString + ` search_path=` + schema
	}
}

// deploySchema runs the scripts ListFile names, in order, on the schema dsn connects to: the same
// list-file format the Postgres store's Deploy reads (one path per line, relative to the schema's
// directory; # starts a comment). It's repeated here so this package imports no heimdall code; the
// store's own deploy test runs its Deploy on the same files.
//
// It takes no lock: each test binary deploys into a schema of its own. A lock across binaries would
// deadlock, because the schema's `create index concurrently` waits for every open transaction in
// the database, including another binary's wait for that lock.
func deploySchema(dsn string) error {

	list := ListFile()
	data, err := os.ReadFile(list)
	if err != nil {
		return err
	}

	db, err := sql.Open(`postgres`, dsn)
	if err != nil {
		return err
	}
	defer db.Close()

	schemaDir := filepath.Dir(filepath.Dir(list))
	for line := range strings.Lines(string(data)) {
		if i := strings.Index(line, `#`); i >= 0 {
			line = line[:i]
		}
		if line = strings.TrimSpace(line); line == `` {
			continue
		}
		script, err := os.ReadFile(filepath.Join(schemaDir, line))
		if err != nil {
			return err
		}
		if _, err := db.ExecContext(context.Background(), string(script)); err != nil {
			return fmt.Errorf("%s: %w", line, err)
		}
	}
	return nil

}

// ListFile is the heimdall schema's list file, found from this source file so it works from any
// package directory.
func ListFile() string {

	_, self, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(self), `..`, `..`, `..`)

	return filepath.Join(root, `assets`, `databases`, `postgres`, `heimdall`, `build`, `heimdall.lst`)

}
