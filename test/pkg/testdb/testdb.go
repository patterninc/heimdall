// Package testdb gives tests a Postgres database with the heimdall schema deployed.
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

	"github.com/patterninc/heimdall/internal/pkg/database"
)

// envVar holds the connection string of the test database.
const envVar = `HEIMDALL_TEST_DATABASE`

var (
	deployOnce sync.Once
	deployed   *database.Database // this binary's schema, once deployed
	deployErr  error
)

// Open returns the test database, deploying the schema on the first call in this test binary.
// It skips the test when HEIMDALL_TEST_DATABASE is not set.
func Open(t *testing.T) *database.Database {

	t.Helper()

	connectionString := os.Getenv(envVar)
	if connectionString == `` {
		t.Skipf("%s is not set (run `make test-integration`)", envVar)
	}

	deployOnce.Do(func() { deployed, deployErr = openSchema(connectionString) })
	if deployErr != nil {
		t.Fatalf("deploy schema: %v", deployErr)
	}

	return &database.Database{ConnectionString: deployed.ConnectionString}

}

// DeploySchema deploys the heimdall schema into db again. Open already does this once per test
// binary; call it only to test that deploying is repeatable.
func DeploySchema(t *testing.T, db *database.Database) {

	t.Helper()

	if err := deploySchema(db); err != nil {
		t.Fatalf("deploy schema: %v", err)
	}

}

// openSchema creates a schema of its own for this test binary, deploys heimdall into it, and
// returns a database whose connections use it.
func openSchema(connectionString string) (*database.Database, error) {

	schema := fmt.Sprintf("test_%d_%d", os.Getpid(), time.Now().UnixNano())

	pool, err := sql.Open(`postgres`, connectionString)
	if err != nil {
		return nil, err
	}
	defer pool.Close()
	if _, err := pool.Exec(`create schema ` + schema); err != nil {
		return nil, fmt.Errorf("create schema %s: %w", schema, err)
	}

	db := &database.Database{ConnectionString: withSearchPath(connectionString, schema)}
	if err := deploySchema(db); err != nil {
		return nil, err
	}
	return db, nil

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

// deploySchema deploys heimdall into the schema db connects to. It takes no lock: each test binary
// deploys into a schema of its own. A lock across binaries would deadlock, because the schema's
// `create index concurrently` waits for every open transaction in the database, including another
// binary's wait for that lock.
func deploySchema(db *database.Database) error {
	return db.Deploy(context.Background(), listFile())
}

// listFile is the schema list file, found from this source file so it works from any package directory.
func listFile() string {

	_, self, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(self), `..`, `..`, `..`)

	return filepath.Join(root, `assets`, `databases`, `postgres`, `heimdall`, `build`, `heimdall.lst`)

}
