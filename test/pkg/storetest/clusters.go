package storetest

import (
	"context"
	"errors"
	"fmt"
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

// mustReconcileClusters reconciles the store with configured as the whole config, and returns the
// first one as read back. Every other cluster in the store that is INACTIVE and has no queued jobs
// becomes DELETED, so a test only looks at its own.
func mustReconcileClusters(t *testing.T, s plugin.ClusterStore, configured ...*cluster.Cluster) *cluster.Cluster {
	t.Helper()
	ctx := context.Background()
	if err := s.Reconcile(ctx, configured); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(ctx, configured[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// TestClusterReconcile records a cluster, then reconciles it with every field changed: the row is updated
// in place, and its tags are replaced, not appended. Its status is the store's, not the config's:
// a restart must not undo a status set through the API.
func (st *suite) testClusterReconcile(t *testing.T) {
	s := st.store(t).Clusters()
	id := uniqueID(`cl`)

	first := newCluster(id, status.Active, `alice`)
	got := mustReconcileClusters(t, s, first)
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
	updated := mustReconcileClusters(t, s, second)
	want := viewCluster(second)
	want.Status = status.Active // kept: the config's status only seeds a new row
	if !reflect.DeepEqual(viewCluster(updated), want) {
		t.Errorf("reconcile: got %+v, want %+v", viewCluster(updated), want)
	}
	if updated.SystemID != got.SystemID || updated.CreatedAt != got.CreatedAt {
		t.Errorf("reconcile: system id %d, created_at %d; want them kept: %d, %d",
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
	got := mustReconcileClusters(t, s, c)

	if !reflect.DeepEqual(viewCluster(got).Context, viewCluster(c).Context) {
		t.Errorf("context: got %v, want %v", viewCluster(got).Context, viewCluster(c).Context)
	}
}

// TestClusterSetStatus changes a cluster's status and records who changed it.
func (st *suite) testClusterSetStatus(t *testing.T) {
	s := st.store(t).Clusters()
	id := uniqueID(`cl`)
	mustReconcileClusters(t, s, newCluster(id, status.Active, `alice`))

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

	configured := []*cluster.Cluster{
		newCluster(prefix+`-a`, status.Active, `alice`),
		newCluster(prefix+`-b`, status.Inactive, `bob`),
		newCluster(prefix+`-c`, status.Deleted, `alice`),
	}
	mustReconcileClusters(t, s, configured...)
	created := map[string]*cluster.Cluster{}
	for _, c := range configured {
		got, err := s.Get(context.Background(), c.ID)
		if err != nil {
			t.Fatal(err)
		}
		created[c.ID] = got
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

// TestClusterReconcileKeepsStatus: a status set through the API survives the next reconcile, which is
// what every restart does.
func (st *suite) testClusterReconcileKeepsStatus(t *testing.T) {
	s := st.store(t).Clusters()
	ctx := context.Background()
	c := newCluster(uniqueID(`cl`), status.Active, `alice`)
	mustReconcileClusters(t, s, c)

	if err := s.SetStatus(ctx, c.ID, status.Inactive, `operator`); err != nil {
		t.Fatal(err)
	}
	if got := mustReconcileClusters(t, s, c); got.Status != status.Inactive {
		t.Errorf("after reconcile: status %v, want %v", got.Status, status.Inactive)
	}
}

// TestClusterReconcileMarksDeleted: an INACTIVE cluster no longer configured becomes DELETED, and its status can't
// be changed; only the config brings it back, with its configured status.
func (st *suite) testClusterReconcileMarksDeleted(t *testing.T) {
	s := st.store(t).Clusters()
	ctx := context.Background()
	kept := newCluster(uniqueID(`cl`), status.Active, `alice`)
	removed := newCluster(uniqueID(`cl`), status.Active, `alice`)
	mustReconcileClusters(t, s, kept, removed)
	mustNil(t, s.SetStatus(ctx, removed.ID, status.Inactive, `operator`))

	mustReconcileClusters(t, s, kept)
	if got, err := s.GetStatus(ctx, removed.ID); err != nil || got.Status != status.Deleted {
		t.Fatalf("removed from config: status %v (err %v), want %v", got, err, status.Deleted)
	}
	if err := s.SetStatus(ctx, removed.ID, status.Active, `operator`); !errors.Is(err, plugin.ErrDeleted) {
		t.Errorf("set status of a DELETED cluster: got %v, want %v", err, plugin.ErrDeleted)
	}

	removed.Status = status.Inactive
	if got := mustReconcileClusters(t, s, removed, kept); got.Status != status.Inactive {
		t.Errorf("back in config: status %v, want its configured %v", got.Status, status.Inactive)
	}
	if got, err := s.GetStatus(ctx, kept.ID); err != nil || got.Status != status.Active {
		t.Errorf("kept: status %v (err %v), want %v", got, err, status.Active)
	}
}

// TestClusterStatuses returns every cluster's status by id, DELETED ones included.
func (st *suite) testClusterStatuses(t *testing.T) {
	s := st.store(t).Clusters()
	ctx := context.Background()
	active := newCluster(uniqueID(`cl`), status.Active, `alice`)
	inactive := newCluster(uniqueID(`cl`), status.Inactive, `alice`)
	removed := newCluster(uniqueID(`cl`), status.Active, `alice`)
	mustReconcileClusters(t, s, active, inactive, removed)
	mustNil(t, s.SetStatus(ctx, removed.ID, status.Inactive, `operator`))
	mustReconcileClusters(t, s, active, inactive)

	got, err := s.Statuses(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]status.Status{active.ID: status.Active, inactive.ID: status.Inactive, removed.ID: status.Deleted} {
		if got[id] != want {
			t.Errorf("%s: status %v, want %v", id, got[id], want)
		}
	}
}

// testClusterListIsComplete: List returns every cluster that matches, never one page of them. The
// API has no cursor for clusters, so a cluster past a page would be unreachable.
func (st *suite) testClusterListIsComplete(t *testing.T) {
	s := st.store(t).Clusters()
	prefix := uniqueID(`all`)

	configured := make([]*cluster.Cluster, catalogListSize)
	for i := range configured {
		configured[i] = newCluster(fmt.Sprintf("%s-%03d", prefix, i), status.Active, `alice`)
	}
	mustReconcileClusters(t, s, configured...)

	got, err := s.List(context.Background(), plugin.CatalogQuery{ID: prefix + `-%`})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(configured) {
		t.Errorf("listed %d clusters, want all %d", len(got), len(configured))
	}
}
