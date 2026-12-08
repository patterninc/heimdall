package heimdall

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/babourine/x/pkg/set"

	"github.com/patterninc/heimdall/internal/pkg/store/postgres"
	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/command"
	"github.com/patterninc/heimdall/pkg/object/status"
	"github.com/patterninc/heimdall/pkg/plugin"
	"github.com/patterninc/heimdall/test/pkg/testdb"
)

var idCounter atomic.Int64

// newDAL returns a Heimdall wired only to the test database: enough for the *_dal.go methods.
// It skips the test when HEIMDALL_TEST_DATABASE is not set.
func newDAL(t *testing.T) *Heimdall {
	t.Helper()
	db := testdb.Open(t)
	return &Heimdall{Database: db, store: plugin.NewStore(postgres.New(db))}
}

// uniqueID returns a short id that no other test or run has used: command and cluster ids are
// varchar(32), and the test database is shared by every test binary in a run.
func uniqueID(prefix string) string {
	return fmt.Sprintf("%s-%s%d", prefix, strconv.FormatInt(time.Now().UnixNano(), 36), idCounter.Add(1))
}

// sorted returns a set's items in order (nil for a nil set), so sets compare with reflect.DeepEqual.
func sorted(s *set.Set[string]) []string {
	if s == nil {
		return nil
	}
	return slices.Sorted(slices.Values(s.Slice()))
}

func tags(items ...string) *set.Set[string] {
	return set.New(items)
}

// fakeCatalog is a CatalogStore that records what heimdall asks of it and answers from its fields.
// It tests heimdall's handlers without a database; the store's own behaviour is tested in its package.
type fakeCatalog[T any] struct {
	item   T     // returned by Get and GetStatus
	items  []T   // returned by List
	err    error // returned by every method
	calls  []string
	stored T
	query  plugin.CatalogQuery
	status struct {
		id   string
		to   status.Status
		user string
	}
}

func (f *fakeCatalog[T]) Upsert(_ context.Context, v T) error {
	f.calls, f.stored = append(f.calls, `Upsert`), v
	return f.err
}

func (f *fakeCatalog[T]) Get(_ context.Context, _ string) (T, error) {
	f.calls = append(f.calls, `Get`)
	return f.item, f.err
}

func (f *fakeCatalog[T]) GetStatus(_ context.Context, _ string) (T, error) {
	f.calls = append(f.calls, `GetStatus`)
	return f.item, f.err
}

func (f *fakeCatalog[T]) SetStatus(_ context.Context, id string, to status.Status, user string) error {
	f.calls = append(f.calls, `SetStatus`)
	f.status.id, f.status.to, f.status.user = id, to, user
	return f.err
}

func (f *fakeCatalog[T]) List(_ context.Context, q plugin.CatalogQuery) ([]T, error) {
	f.calls, f.query = append(f.calls, `List`), q
	return f.items, f.err
}

// newFakeCatalog returns a Heimdall whose commands and clusters are kept by fakes.
func newFakeCatalog() (*Heimdall, *fakeCatalog[*command.Command], *fakeCatalog[*cluster.Cluster]) {
	commands, clusters := &fakeCatalog[*command.Command]{}, &fakeCatalog[*cluster.Cluster]{}
	return &Heimdall{store: &plugin.Store{Commands: commands, Clusters: clusters}}, commands, clusters
}
