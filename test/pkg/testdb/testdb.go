// Package testdb gives tests a Postgres database with the heimdall schema deployed.
//
// Tests that use it are skipped unless HEIMDALL_TEST_DATABASE holds a connection string.
// `make test-integration` sets it to a throwaway database that is recreated on every run.
package testdb

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	_ "github.com/lib/pq"

	"github.com/patterninc/heimdall/internal/pkg/database"
)

// envVar holds the connection string of the test database.
const envVar = `HEIMDALL_TEST_DATABASE`

// deployLockID is the pg_advisory_lock key that serializes schema deploys. `go test ./...` runs
// package test binaries in parallel against the same database, and concurrent
// `create table if not exists` can fail on a unique violation in the catalog.
const deployLockID = 7_446_812_001

var (
	deployOnce sync.Once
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

	db := &database.Database{ConnectionString: connectionString}
	deployOnce.Do(func() { deployErr = deploySchema(db) })
	if deployErr != nil {
		t.Fatalf("deploy schema: %v", deployErr)
	}

	return db

}

// DeploySchema deploys the heimdall schema into db again. Open already does this once per test
// binary; call it only to test that deploying is repeatable.
func DeploySchema(t *testing.T, db *database.Database) {

	t.Helper()

	if err := deploySchema(db); err != nil {
		t.Fatalf("deploy schema: %v", err)
	}

}

func deploySchema(db *database.Database) error {

	ctx := context.Background()

	pool, err := sql.Open(`postgres`, db.ConnectionString)
	if err != nil {
		return err
	}
	defer pool.Close()

	// advisory locks belong to a session, so lock and unlock on one connection
	conn, err := pool.Conn(ctx)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer conn.Close()

	if _, err := conn.ExecContext(ctx, `select pg_advisory_lock($1)`, deployLockID); err != nil {
		return fmt.Errorf("lock: %w", err)
	}
	defer conn.ExecContext(ctx, `select pg_advisory_unlock($1)`, deployLockID)

	return db.Deploy(listFile())

}

// listFile is the schema list file, found from this source file so it works from any package directory.
func listFile() string {

	_, self, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(self), `..`, `..`, `..`)

	return filepath.Join(root, `assets`, `databases`, `postgres`, `heimdall`, `build`, `heimdall.lst`)

}
