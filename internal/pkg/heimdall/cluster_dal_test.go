package heimdall

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/babourine/x/pkg/set"

	"github.com/patterninc/heimdall/internal/pkg/database"
	heimdallContext "github.com/patterninc/heimdall/pkg/context"
	"github.com/patterninc/heimdall/pkg/object"
	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/status"
)

// These tests mirror command_dal_test.go; keep the two in step.

// clusterView is what the DAL stores for a cluster, in a form reflect.DeepEqual can compare.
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

func mustSubmitCluster(t *testing.T, h *Heimdall, c *cluster.Cluster) *cluster.Cluster {
	t.Helper()
	got, err := h.submitCluster(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	return got.(*cluster.Cluster)
}

// TestClusterUpsert inserts a cluster, then upserts it with every field changed except the version
// (see TestWantClusterUpsertUpdatesVersion): the row is updated in place, and tags are replaced,
// not appended.
func TestClusterUpsert(t *testing.T) {
	h := newDAL(t)
	id := uniqueID(`cl`)

	first := newCluster(id, status.Active, `alice`)
	got := mustSubmitCluster(t, h, first)
	if !reflect.DeepEqual(viewCluster(got), viewCluster(first)) {
		t.Fatalf("insert: got %+v, want %+v", viewCluster(got), viewCluster(first))
	}

	second := &cluster.Cluster{
		Object: object.Object{
			ID: id, Name: id + `-2`, Version: first.Version, User: `bob`, Description: `second`,
			Tags:    tags(`c`),
			Context: &heimdallContext.Context{`k2`: `v2`},
		},
		Status: status.Inactive,
	}
	updated := mustSubmitCluster(t, h, second)
	if !reflect.DeepEqual(viewCluster(updated), viewCluster(second)) {
		t.Errorf("upsert: got %+v, want %+v", viewCluster(updated), viewCluster(second))
	}
	if updated.SystemID != got.SystemID || updated.CreatedAt != got.CreatedAt {
		t.Errorf("upsert: system id %d, created_at %d; want them kept: %d, %d",
			updated.SystemID, updated.CreatedAt, got.SystemID, got.CreatedAt)
	}
}

// WHAT: the cluster upsert updates the version on conflict, as the command upsert does. In
// queries/cluster/upsert.sql, add to the `on conflict (cluster_id) do update set` list:
//
//	cluster_version = excluded.cluster_version,
//
// WHY: re-registering a cluster with a new version keeps the old one, so the API and UI show a
// stale version. The command and cluster DALs must behave the same. The omission dates from
// the first commit (6d20d36) with no stated reason; command_version has always been updated.
func TestWantClusterUpsertUpdatesVersion(t *testing.T) {
	t.Skip("want: re-registering a cluster updates its version")
	h := newDAL(t)
	id := uniqueID(`cl`)

	mustSubmitCluster(t, h, newCluster(id, status.Active, `alice`))
	c := newCluster(id, status.Active, `alice`)
	c.Version = `2`

	if got := mustSubmitCluster(t, h, c); got.Version != `2` {
		t.Errorf("version after upsert: got %s, want 2", got.Version)
	}
}

// WHAT: upserting a cluster with no tags (an empty list, or the field left out) stores none. Same
// fix as TestWantCommandUpsertClearsTags, in clusterUpsert:
//
//	if c.Tags != nil && c.Tags.Len() > 0 { /* insert tags */ }
//
// WHY: same bug as for commands: `"tags": []` on PUT /cluster/{id} fails with a SQL syntax
// error, and leaving the field out panics in SliceAny.
func TestWantClusterUpsertClearsTags(t *testing.T) {
	t.Skip("want: a cluster upsert with empty or missing tags stores none")
	h := newDAL(t)

	tests := []struct {
		name string
		tags func() *set.Set[string]
	}{
		{`empty`, func() *set.Set[string] { return tags() }},
		{`missing`, func() *set.Set[string] { return nil }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newCluster(uniqueID(`cl`), status.Active, `alice`)
			mustSubmitCluster(t, h, c)

			c.Tags = tt.tags()
			if got := mustSubmitCluster(t, h, c); got.Tags.Len() != 0 {
				t.Errorf("tags %v; want none", sorted(got.Tags))
			}
		})
	}
}

// TestClusterContextKeepsSecrets checks that sensitive context values are stored and read back
// as is: only API responses and `heimdall print` redact them, and plugins need the real values.
func TestClusterContextKeepsSecrets(t *testing.T) {
	h := newDAL(t)

	c := newCluster(uniqueID(`cl`), status.Active, `alice`)
	c.Context = &heimdallContext.Context{
		`password`: `s3cret`,
		`nested`:   map[string]any{`token`: `t0k`},
	}
	got := mustSubmitCluster(t, h, c)

	if !reflect.DeepEqual(viewCluster(got).Context, viewCluster(c).Context) {
		t.Errorf("context: got %v, want %v", viewCluster(got).Context, viewCluster(c).Context)
	}
}

// TestClusterStatusUpdate changes a cluster's status and records who changed it.
func TestClusterStatusUpdate(t *testing.T) {
	h := newDAL(t)
	id := uniqueID(`cl`)
	mustSubmitCluster(t, h, newCluster(id, status.Active, `alice`))

	ctx := context.Background()
	res, err := h.updateClusterStatus(ctx, &cluster.Cluster{Object: object.Object{ID: id, User: `bob`}, Status: status.Inactive})
	if err != nil {
		t.Fatal(err)
	}
	if s := res.(*cluster.Cluster).Status; s != status.Inactive {
		t.Errorf("update returned status %v, want %v", s, status.Inactive)
	}

	got, err := h.getCluster(ctx, &cluster.Cluster{Object: object.Object{ID: id}})
	if err != nil {
		t.Fatal(err)
	}
	if c := got.(*cluster.Cluster); c.Status != status.Inactive || c.User != `bob` {
		t.Errorf("after update: status %v, user %s; want %v, bob", c.Status, c.User, status.Inactive)
	}
}

func TestClusterUnknownID(t *testing.T) {
	h := newDAL(t)
	ctx := context.Background()
	unknown := &cluster.Cluster{Object: object.Object{ID: uniqueID(`missing`), User: `bob`}, Status: status.Inactive}

	tests := []struct {
		name string
		call func() (any, error)
	}{
		{`get`, func() (any, error) { return h.getCluster(ctx, unknown) }},
		{`get status`, func() (any, error) { return h.getClusterStatus(ctx, unknown) }},
		{`update status`, func() (any, error) { return h.updateClusterStatus(ctx, unknown) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := tt.call(); !errors.Is(err, ErrUnknownClusterID) {
				t.Errorf("got error %v, want %v", err, ErrUnknownClusterID)
			}
		})
	}
}

// TestClusterListFilters lists three clusters under a prefix no other test uses. Results are newest
// first and carry their tags. Clusters have no plugin filter (commands do).
func TestClusterListFilters(t *testing.T) {
	h := newDAL(t)
	prefix := uniqueID(`ls`)

	created := map[string]*cluster.Cluster{}
	for _, c := range []*cluster.Cluster{
		newCluster(prefix+`-a`, status.Active, `alice`),
		newCluster(prefix+`-b`, status.Inactive, `bob`),
		newCluster(prefix+`-c`, status.Deleted, `alice`),
	} {
		created[c.ID] = mustSubmitCluster(t, h, c)
	}

	tests := []struct {
		name   string
		filter database.Filter
		want   []string // ids, newest first
	}{
		{`name only`, database.Filter{}, []string{`c`, `b`, `a`}},
		{`status list`, database.Filter{`status`: `ACTIVE,INACTIVE`}, []string{`b`, `a`}},
		{`username`, database.Filter{`username`: `bob`}, []string{`b`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.filter[`name`] = prefix + `-%`
			res, err := h.getClusters(context.Background(), &tt.filter)
			if err != nil {
				t.Fatal(err)
			}

			var ids []string
			for _, c := range res.(*resultset).Data.([]*cluster.Cluster) {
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

func TestClusterStatuses(t *testing.T) {
	h := newDAL(t)

	res, err := h.getClusterStatuses(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}

	want := []any{`ACTIVE`, `DELETED`, `INACTIVE`}
	if !reflect.DeepEqual(res, want) {
		t.Errorf("got %v, want %v", res, want)
	}
}
