package heimdall

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"testing"

	"github.com/babourine/x/pkg/set"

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

// TestClusterHandlersMapStoreErrors: the store's ErrNotFound is the API's unknown cluster_id, and
// any other store error reaches the caller unchanged.
func TestClusterHandlersMapStoreErrors(t *testing.T) {

	ctx := asCaller(`bob`)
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
		{`deleted`, fmt.Errorf("%w: cluster c1", plugin.ErrDeleted), ErrCatalogEntryDeleted},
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

// TestUpdateClusterStatus passes the id, new status and user to the store, then returns the
// status as the store reads it back.
func TestUpdateClusterStatus(t *testing.T) {

	h, _, clusters := newFakeCatalog()
	clusters.item = &cluster.Cluster{Status: status.Inactive}

	got, err := h.updateClusterStatus(asCaller(`bob`),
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

// The API sets a cluster ACTIVE or INACTIVE, never DELETED (only the config removes one) and never no
// status at all; neither reaches the store.
func TestUpdateClusterStatusRefuses(t *testing.T) {
	for _, s := range []status.Status{status.Deleted, 0} {
		h, _, clusters := newFakeCatalog()
		_, err := h.updateClusterStatus(asCaller(`bob`), &cluster.Cluster{Object: object.Object{ID: `x1`, User: `bob`}, Status: s})
		if !errors.Is(err, ErrBadRequest) {
			t.Errorf("status %d: got error %v, want %v", s, err, ErrBadRequest)
		}
		if len(clusters.calls) > 0 {
			t.Errorf("status %d: store calls %v, want none", s, clusters.calls)
		}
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

// TestClusterStatuses lists every cluster status by name, sorted: the API's answer needs no database.
func TestClusterStatuses(t *testing.T) {
	res, err := (&Heimdall{}).getClusterStatuses(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}

	want := []string{`ACTIVE`, `DELETED`, `INACTIVE`}
	if !reflect.DeepEqual(res, want) {
		t.Errorf("got %v, want %v", res, want)
	}
}

// Only an admin sets a cluster's status; anyone else gets 403 and the store isn't asked. Without
// an admins section every identified caller is an admin; an empty one names nobody.
func TestClusterStatusNeedsAdmin(t *testing.T) {
	admins := &Admins{Users: *set.New([]string{`root`}), Groups: *set.New([]string{`ops`})}
	tests := []struct {
		name       string
		admins     *Admins
		ctx        context.Context
		wantStatus int // 0: no error
	}{
		{`admin by user`, admins, asCaller(`root`), 0},
		{`admin by group`, admins, asCaller(`dave`, `data`, `ops`), 0},
		{`another user`, admins, asCaller(`mallory`), http.StatusForbidden},
		{`another user in another group`, admins, asCaller(`mallory`, `data`), http.StatusForbidden},
		{`empty admins section`, &Admins{}, asCaller(`root`), http.StatusForbidden},
		{`no admins section`, nil, asCaller(`mallory`), 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, _, clusters := newFakeCatalog()
			h.Admins = tt.admins
			clusters.item = &cluster.Cluster{Status: status.Inactive}

			_, err := h.updateClusterStatus(tt.ctx, &cluster.Cluster{Object: object.Object{ID: `x1`}, Status: status.Inactive})
			if got := statusOf(err); got != tt.wantStatus {
				t.Fatalf("got error %v (status %d), want status %d", err, got, tt.wantStatus)
			}
			if tt.wantStatus != 0 && len(clusters.calls) > 0 {
				t.Errorf("store calls %v, want none", clusters.calls)
			}
		})
	}
}
