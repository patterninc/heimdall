package heimdall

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

// These tests mirror command_dal_test.go; keep the two in step.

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

// TestClusterHandlersMapStoreErrors: the store's ErrNotFound is the API's unknown cluster_id, and
// any other store error reaches the caller unchanged.
func TestClusterHandlersMapStoreErrors(t *testing.T) {

	ctx := context.Background()
	c := &cluster.Cluster{Object: object.Object{ID: `c1`, User: `bob`}, Status: status.Inactive}
	boom := errors.New(`boom`)

	handlers := []struct {
		name string
		call func(h *Heimdall) (any, error)
	}{
		{`get`, func(h *Heimdall) (any, error) { return h.getCluster(ctx, c) }},
		{`get status`, func(h *Heimdall) (any, error) { return h.getClusterStatus(ctx, c) }},
		{`update status`, func(h *Heimdall) (any, error) { return h.updateClusterStatus(ctx, c) }},
	}
	storeErrors := []struct {
		name string
		err  error
		want error
	}{
		{`not found`, fmt.Errorf("%w: cluster c1", plugin.ErrNotFound), ErrUnknownClusterID},
		{`other`, boom, boom},
	}
	for _, hd := range handlers {
		for _, se := range storeErrors {
			t.Run(hd.name+`/`+se.name, func(t *testing.T) {
				h, _, clusters := newFakeCatalog()
				clusters.err = se.err
				if _, err := hd.call(h); !errors.Is(err, se.want) {
					t.Errorf("got error %v, want %v", err, se.want)
				}
			})
		}
	}

}

// TestSubmitCluster stores the cluster, then returns it as the store reads it back. A cluster
// without routing tags is the client's mistake and never reaches the store.
func TestSubmitCluster(t *testing.T) {

	stored := newCluster(`c1`, status.Active, `alice`)
	boom := errors.New(`boom`)

	tests := []struct {
		name      string
		cluster   *cluster.Cluster
		storeErr  error
		wantErr   error
		wantCalls []string
	}{
		{`stored and read back`, newCluster(`c1`, status.Active, `alice`), nil, nil, []string{`Upsert`, `Get`}},
		{`no tags`, &cluster.Cluster{Object: object.Object{ID: `c1`}}, nil, ErrBadRequest, nil},
		{`store fails`, newCluster(`c1`, status.Active, `alice`), boom, boom, []string{`Upsert`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, _, clusters := newFakeCatalog()
			clusters.item, clusters.err = stored, tt.storeErr

			got, err := h.submitCluster(context.Background(), tt.cluster)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("got error %v, want %v", err, tt.wantErr)
			}
			if !reflect.DeepEqual(clusters.calls, tt.wantCalls) {
				t.Errorf("store calls %v, want %v", clusters.calls, tt.wantCalls)
			}
			if tt.wantErr == nil && (clusters.stored != tt.cluster || got != stored) {
				t.Errorf("stored %p and returned %v; want %p stored and the store's copy returned", clusters.stored, got, tt.cluster)
			}
		})
	}

}

// TestUpdateClusterStatus passes the id, new status and user to the store, then returns the
// status as the store reads it back.
func TestUpdateClusterStatus(t *testing.T) {

	h, _, clusters := newFakeCatalog()
	clusters.item = &cluster.Cluster{Status: status.Inactive}

	got, err := h.updateClusterStatus(context.Background(),
		&cluster.Cluster{Object: object.Object{ID: `c1`, User: `bob`}, Status: status.Inactive})
	if err != nil {
		t.Fatal(err)
	}

	if s := clusters.status; s.id != `c1` || s.to != status.Inactive || s.user != `bob` {
		t.Errorf("set status %+v, want c1, %v, bob", s, status.Inactive)
	}
	if want := []string{`SetStatus`, `GetStatus`}; !reflect.DeepEqual(clusters.calls, want) {
		t.Errorf("store calls %v, want %v", clusters.calls, want)
	}
	if got != clusters.item {
		t.Errorf("returned %v, want the store's status", got)
	}

}

// TestGetClusters turns the query string into the store's query and wraps the result. A status
// list of only unknown names matches nothing, without asking the store.
func TestGetClusters(t *testing.T) {

	listed := []*cluster.Cluster{newCluster(`c1`, status.Active, `alice`)}
	boom := errors.New(`boom`)

	tests := []struct {
		name      string
		filter    catalogFilter
		storeErr  error
		wantQuery plugin.CatalogQuery
		wantErr   error
		wantCalls []string
	}{
		{
			name:      `every filter`,
			filter:    catalogFilter{ID: `c%`, Name: `n%`, Version: `1`, Username: `bob`, Plugin: `shell`, Status: `active, INACTIVE`},
			wantQuery: plugin.CatalogQuery{ID: `c%`, Name: `n%`, Version: `1`, User: `bob`, Plugin: `shell`, Statuses: []status.Status{status.Active, status.Inactive}},
			wantCalls: []string{`List`},
		},
		{name: `no filter`, wantCalls: []string{`List`}},
		{name: `only unknown statuses`, filter: catalogFilter{Status: `GONE`}},
		{name: `store fails`, storeErr: boom, wantErr: boom, wantCalls: []string{`List`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, _, clusters := newFakeCatalog()
			clusters.items, clusters.err = listed, tt.storeErr

			got, err := h.getClusters(context.Background(), &tt.filter)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("got error %v, want %v", err, tt.wantErr)
			}
			if !reflect.DeepEqual(clusters.calls, tt.wantCalls) {
				t.Errorf("store calls %v, want %v", clusters.calls, tt.wantCalls)
			}
			if tt.wantErr != nil {
				return
			}
			if tt.wantCalls == nil {
				if rs, ok := got.(*resultset); !ok || rs.Data != nil {
					t.Errorf("returned %#v, want an empty resultset", got)
				}
				return
			}
			if !reflect.DeepEqual(clusters.query, tt.wantQuery) {
				t.Errorf("query %+v, want %+v", clusters.query, tt.wantQuery)
			}
			if rs, ok := got.(*resultset); !ok || !reflect.DeepEqual(rs.Data, listed) {
				t.Errorf("returned %#v, want a resultset of the store's clusters", got)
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
