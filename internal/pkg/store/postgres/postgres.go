// Package postgres is heimdall's store on PostgreSQL. Its schema is deployed from
// assets/databases/postgres/heimdall by deploydb.
package postgres

import (
	"database/sql"
	"errors"
	"fmt"

	"github.com/lib/pq"

	"github.com/patterninc/heimdall/internal/pkg/database"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// store keeps heimdall's commands, clusters and jobs in PostgreSQL.
type store struct {
	db       *database.Database
	commands *commandStore
	clusters *clusterStore
	jobs     *jobStore
}

// New returns a store on db.
func New(db *database.Database) plugin.Storer {
	return &store{
		db:       db,
		commands: &commandStore{db: db},
		clusters: &clusterStore{db: db},
		jobs:     &jobStore{db: db},
	}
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
