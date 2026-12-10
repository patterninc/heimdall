package storetest

import (
	"context"
	"errors"
	"reflect"
	"testing"

	heimdallContext "github.com/patterninc/heimdall/pkg/context"
	"github.com/patterninc/heimdall/pkg/object"
	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/status"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// These tests mirror commands_test.go; keep the two in step.

// clusterView is what the store keeps for a cluster, in a form reflect.DeepEqual can compare.
type clusterView struct {
	ID, Name, Version, User, Description string
	Status                               status.Status
	Tags                                 []string
	Context                              map[string]any
}

func viewCluster(c *cluster.Cluster) clusterView {
	v := clusterView{
		ID: c.ID, Name: c.Name, Version: c.Version, User: c.User, Description: c.Description,
		Status: c.Status, Tags: sorted(c.Tags),
	}
	if c.Context != nil {
		v.Context = map[string]any(*c.Context)
	}
	return v
}

func newCluster(id string, s status.Status, user string) *cluster.Cluster {
	return &cluster.Cluster{
		Object: object.Object{
			ID: id, Name: id, Version: `1`, User: user, Description: `first`,
			Tags:    tags(`a`, `b`),
			Context: &heimdallContext.Context{`k`: `v`},
		},
		Status: s,
	}
}

// mustUpsertCluster stores c and returns it as read back.
func mustUpsertCluster(t *testing.T, s plugin.ClusterStore, c *cluster.Cluster) *cluster.Cluster {
	t.Helper()
	ctx := context.Background()
	if err := s.Upsert(ctx, c); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// TestClusterUpsert inserts a cluster, then upserts it with every field changed: the row is updated
// in place, and tags are replaced, not appended. (The version used to be left out of the update.)
func (st *suite) testClusterUpsert(t *testing.T) {
	s := st.store(t).Clusters()
	id := uniqueID(`cl`)

	first := newCluster(id, status.Active, `alice`)
	got := mustUpsertCluster(t, s, first)
	if !reflect.DeepEqual(viewCluster(got), viewCluster(first)) {
		t.Fatalf("insert: got %+v, want %+v", viewCluster(got), viewCluster(first))
	}

	second := &cluster.Cluster{
		Object: object.Object{
			ID: id, Name: id + `-2`, Version: `2`, User: `bob`, Description: `second`,
			Tags:    tags(`c`),
			Context: &heimdallContext.Context{`k2`: `v2`},
		},
		Status: status.Inactive,
	}
	updated := mustUpsertCluster(t, s, second)
	if !reflect.DeepEqual(viewCluster(updated), viewCluster(second)) {
		t.Errorf("upsert: got %+v, want %+v", viewCluster(updated), viewCluster(second))
	}
	if updated.SystemID != got.SystemID || updated.CreatedAt != got.CreatedAt {
		t.Errorf("upsert: system id %d, created_at %d; want them kept: %d, %d",
			updated.SystemID, updated.CreatedAt, got.SystemID, got.CreatedAt)
	}
}

// TestClusterContextKeepsSecrets checks that sensitive context values are stored and read back
// as is: only API responses and `heimdall print` redact them, and plugins need the real values.
func (st *suite) testClusterContextKeepsSecrets(t *testing.T) {
	s := st.store(t).Clusters()

	c := newCluster(uniqueID(`cl`), status.Active, `alice`)
	c.Context = &heimdallContext.Context{
		`password`: `s3cret`,
		`nested`:   map[string]any{`token`: `t0k`},
	}
	got := mustUpsertCluster(t, s, c)

	if !reflect.DeepEqual(viewCluster(got).Context, viewCluster(c).Context) {
		t.Errorf("context: got %v, want %v", viewCluster(got).Context, viewCluster(c).Context)
	}
}

// TestClusterSetStatus changes a cluster's status and records who changed it.
func (st *suite) testClusterSetStatus(t *testing.T) {
	s := st.store(t).Clusters()
	id := uniqueID(`cl`)
	mustUpsertCluster(t, s, newCluster(id, status.Active, `alice`))

	ctx := context.Background()
	if err := s.SetStatus(ctx, id, status.Inactive, `bob`); err != nil {
		t.Fatal(err)
	}

	statusOnly, err := s.GetStatus(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if statusOnly.Status != status.Inactive || statusOnly.UpdatedAt == 0 {
		t.Errorf("status %v, updated_at %d; want %v and a time", statusOnly.Status, statusOnly.UpdatedAt, status.Inactive)
	}

	got, err := s.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != status.Inactive || got.User != `bob` {
		t.Errorf("after update: status %v, user %s; want %v, bob", got.Status, got.User, status.Inactive)
	}
}

func (st *suite) testClusterUnknownID(t *testing.T) {
	s := st.store(t).Clusters()
	ctx := context.Background()
	id := uniqueID(`missing`)

	tests := []struct {
		name string
		call func() error
	}{
		{`get`, func() error { _, err := s.Get(ctx, id); return err }},
		{`get status`, func() error { _, err := s.GetStatus(ctx, id); return err }},
		{`set status`, func() error { return s.SetStatus(ctx, id, status.Inactive, `bob`) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.call(); !errors.Is(err, plugin.ErrNotFound) {
				t.Errorf("got error %v, want %v", err, plugin.ErrNotFound)
			}
		})
	}
}

// TestClusterList lists three clusters under a prefix no other test uses. Results are newest
// first and carry their tags. Clusters have no plugin, so a plugin filter is ignored.
func (st *suite) testClusterList(t *testing.T) {
	s := st.store(t).Clusters()
	prefix := uniqueID(`ls`)

	created := map[string]*cluster.Cluster{}
	for _, c := range []*cluster.Cluster{
		newCluster(prefix+`-a`, status.Active, `alice`),
		newCluster(prefix+`-b`, status.Inactive, `bob`),
		newCluster(prefix+`-c`, status.Deleted, `alice`),
	} {
		created[c.ID] = mustUpsertCluster(t, s, c)
	}

	tests := []struct {
		name  string
		query plugin.CatalogQuery
		want  []string // ids, newest first
	}{
		{`name only`, plugin.CatalogQuery{}, []string{`c`, `b`, `a`}},
		{`id`, plugin.CatalogQuery{ID: prefix + `-b`}, []string{`b`}},
		{`version`, plugin.CatalogQuery{Version: `2`}, nil},
		{`statuses`, plugin.CatalogQuery{Statuses: []status.Status{status.Active, status.Inactive}}, []string{`b`, `a`}},
		{`user`, plugin.CatalogQuery{User: `bob`}, []string{`b`}},
		{`plugin is ignored`, plugin.CatalogQuery{Plugin: `shell`}, []string{`c`, `b`, `a`}},
		{`all filters`, plugin.CatalogQuery{User: `alice`, Statuses: []status.Status{status.Deleted}}, []string{`c`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.query.Name = prefix + `-%`
			got, err := s.List(context.Background(), tt.query)
			if err != nil {
				t.Fatal(err)
			}

			var ids []string
			for _, c := range got {
				ids = append(ids, c.ID[len(prefix)+1:])
				if want := created[c.ID]; want == nil {
					t.Errorf("listed %s, which this test did not create", c.ID)
				} else if !reflect.DeepEqual(viewCluster(c), viewCluster(want)) {
					t.Errorf("listed %+v, want %+v", viewCluster(c), viewCluster(want))
				}
			}
			if !reflect.DeepEqual(ids, tt.want) {
				t.Errorf("got %v, want %v", ids, tt.want)
			}
		})
	}
}
