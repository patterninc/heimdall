package database

import (
	"context"
	"database/sql"
	"sync"
	"time"

	"github.com/babourine/x/pkg/set"
	"github.com/hladush/go-telemetry/pkg/telemetry"
	_ "github.com/lib/pq"
)

const (
	dbDriverName = `postgres`
	maxOpenConns = 25
	maxIdleConns = 10
)

var (
	newSessionMethod = telemetry.NewMethod("db_connection", "new_session")
)

type Database struct {
	ConnectionString string `yaml:"connection_string,omitempty" json:"connection_string,omitempty"`
	MaxOpenConns     int    `yaml:"max_open_conns,omitempty" json:"max_open_conns,omitempty"`
	MaxIdleConns     int    `yaml:"max_idle_conns,omitempty" json:"max_idle_conns,omitempty"`

	once sync.Once
	db   *sql.DB
	err  error
}

// Session runs queries on one connection pool, inside a transaction when it has one. Every query
// uses the session's context: when it's done, the query stops and a transaction rolls back.
type Session struct {
	ctx       context.Context
	db        *sql.DB
	trx       *sql.Tx
	committed bool
}

// queryer is what *sql.DB and *sql.Tx have in common.
type queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func (s *Session) queryer() queryer {

	if s.trx != nil {
		return s.trx
	}

	return s.db

}

func (d *Database) conn() (*sql.DB, error) {

	d.once.Do(func() {
		d.db, d.err = sql.Open(dbDriverName, d.ConnectionString)
		if d.err != nil {
			return
		}
		maxOpen, maxIdle := d.MaxOpenConns, d.MaxIdleConns
		if maxOpen <= 0 {
			maxOpen = maxOpenConns
		}
		if maxIdle <= 0 {
			maxIdle = maxIdleConns
		}
		d.db.SetMaxOpenConns(maxOpen)
		d.db.SetMaxIdleConns(maxIdle)
		d.db.SetConnMaxLifetime(30 * time.Minute)
		d.db.SetConnMaxIdleTime(5 * time.Minute)
	})

	return d.db, d.err

}

// NewSession opens a session whose queries run without a deadline.
func (d *Database) NewSession(withTransaction bool) (*Session, error) {
	return d.NewSessionContext(context.Background(), withTransaction)
}

// NewSessionContext opens a session whose queries stop when ctx is done.
func (d *Database) NewSessionContext(ctx context.Context, withTransaction bool) (*Session, error) {

	// Track session creation metrics
	transactionLabel := "false"
	if withTransaction {
		transactionLabel = "true"
	}

	defer newSessionMethod.RecordLatency(time.Now(), "with_transaction", transactionLabel)
	newSessionMethod.CountRequest("with_transaction", transactionLabel)

	var err error

	s := &Session{ctx: ctx}

	// Track database connection creation
	connectionStart := time.Now()
	newSessionMethod.CountRequest("with_transaction", transactionLabel)

	// open connection
	if s.db, err = d.conn(); err != nil {
		newSessionMethod.LogAndCountError(err, "with_transaction", transactionLabel)
		return nil, err
	}

	newSessionMethod.RecordLatency(connectionStart, "with_transaction", transactionLabel)
	newSessionMethod.CountSuccess("with_transaction", transactionLabel)

	// start transaction
	if withTransaction {
		if s.trx, err = s.db.BeginTx(ctx, nil); err != nil {
			newSessionMethod.LogAndCountError(err, "with_transaction", transactionLabel)
			return nil, err
		}
	}

	newSessionMethod.CountSuccess("with_transaction", transactionLabel)
	return s, nil

}

func (s *Session) Close() error {

	if s.trx != nil && !s.committed {
		s.trx.Rollback()
	}

	return nil

}

func (s *Session) Commit() error {

	if s.trx != nil {
		if err := s.trx.Commit(); err != nil {
			return err
		}
		s.committed = true
	}

	return nil

}

func (s *Session) Rollback() error {

	if s.trx != nil {
		return s.trx.Rollback()
	}

	return nil

}

func (s *Session) InsertRow(query string, args ...any) (int64, error) {

	rowID := int64(0)
	if err := s.queryer().QueryRowContext(s.ctx, query, args...).Scan(&rowID); err != nil {
		return 0, err
	}

	return rowID, nil

}

// Exec runs query and returns the number of rows it affected.
func (s *Session) Exec(query string, args ...any) (int64, error) {

	result, err := s.queryer().ExecContext(s.ctx, query, args...)
	if err != nil {
		return 0, err
	}

	return result.RowsAffected()

}

func (s *Session) QueryRow(query string, args ...any) (*sql.Row, error) {

	row := s.queryer().QueryRowContext(s.ctx, query, args...)

	if err := row.Err(); err != nil {
		return nil, err
	}

	return row, nil

}

func (s *Session) Query(query string, args ...any) (*sql.Rows, error) {

	return s.queryer().QueryContext(s.ctx, query, args...)

}

func (s *Session) SelectSet(query string, args ...any) (*set.Set[string], error) {

	result := set.New([]string{})

	// through the pool, not the session's transaction: callers read sets while they're still reading
	// another query's rows, which one connection can't do
	rows, err := s.db.QueryContext(s.ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var item string

	for rows.Next() {
		if err := rows.Scan(&item); err != nil {
			return nil, err
		}
		result.Add(item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	return result, nil

}

// Close closes the connection pool, which the first session opened. A Database opened for one
// task must be closed when the task ends, or its idle connections stay open on the server.
// Closing a Database no session has used is a no-op.
func (d *Database) Close() error {
	if d.db == nil {
		return nil
	}
	return d.db.Close()
}
