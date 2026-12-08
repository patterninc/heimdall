// Package postgres is heimdall's store on PostgreSQL. Its schema is deployed from
// assets/databases/postgres/heimdall by deploydb, through the store's Deploy.
package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/lib/pq"

	"github.com/patterninc/heimdall/internal/pkg/database"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// Plugin is the store.postgres plugin: heimdall's default store. The `store:` section configures it:
//
//	store:
//	  connection_string: postgres://heimdall@db:5432/heimdall?sslmode=disable
//	  max_open_conns: 25
//	  max_idle_conns: 10
var Plugin = plugin.StorePlugin(`postgres`, func() *store { return &store{} })

var errConnectionStringRequired = errors.New(`connection_string is required`)

// store keeps heimdall's commands, clusters and jobs in PostgreSQL.
type store struct {
	Settings database.Database `yaml:",inline"`

	db       *database.Database
	commands *commandStore
	clusters *clusterStore
	jobs     *jobStore
}

// Init checks the settings and wires the stores to the database they configure. It opens no
// connection: the pool connects on first use.
func (s *store) Init() error {
	if s.Settings.ConnectionString == `` {
		return errConnectionStringRequired
	}
	s.use(&s.Settings)
	return nil
}

// New returns a store on db, for code that already has a database: tests, mostly.
func New(db *database.Database) plugin.Storer {
	s := &store{}
	s.use(db)
	return s
}

func (s *store) use(db *database.Database) {
	s.db = db
	s.commands = &commandStore{db: db}
	s.clusters = &clusterStore{db: db}
	s.jobs = &jobStore{db: db}
}

// Deploy runs the scripts listFile names against the store's database: plugin.Deployer.
func (s *store) Deploy(ctx context.Context, listFile string) error {
	return s.db.Deploy(ctx, listFile)
}

func (s *store) Commands() plugin.CommandStore { return s.commands }
func (s *store) Clusters() plugin.ClusterStore { return s.clusters }
func (s *store) Jobs() plugin.JobStore         { return s.jobs }

// notFound turns sql.ErrNoRows into plugin.ErrNotFound, naming what wasn't found.
func notFound(err error, what, id string) error {
	if errors.Is(err, sql.ErrNoRows) {
		return missing(what, id)
	}
	return err
}

func missing(what, id string) error {
	return fmt.Errorf("%w: %s %s", plugin.ErrNotFound, what, id)
}

// replaceSet replaces the rows of a set the object with this system id owns (its tags, say): it
// deletes them all, then inserts items, one row each.
func replaceSet(sess *database.Session, deleteQuery, insertQuery string, systemID int64, items []any) error {

	if _, err := sess.Exec(deleteQuery, systemID); err != nil {
		return err
	}

	if len(items) == 0 {
		return nil
	}

	query, args, err := database.PrepareSliceQuery(insertQuery, `($1, $%d)`, items, systemID)
	if err != nil {
		return err
	}

	_, err = sess.Exec(query, args...)
	return err

}

// intArray passes ids as a PostgreSQL int[] parameter.
func intArray[T ~byte | ~int](ids []T) any {
	out := make([]int64, len(ids))
	for i, id := range ids {
		out[i] = int64(id)
	}
	return pq.Array(out)
}
