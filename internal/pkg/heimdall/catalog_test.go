package heimdall

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/command"
	"github.com/patterninc/heimdall/pkg/object/status"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// The query string of GET /commands and GET /clusters becomes the store's typed query. Status names
// match in any case. An unknown name matches no row, as it always has: it's dropped, and a list
// of only unknown names matches nothing.
func TestCatalogFilterQuery(t *testing.T) {

	tests := []struct {
		name   string
		filter catalogFilter
		want   plugin.CatalogQuery
		wantOK bool
	}{
		{`empty matches everything`, catalogFilter{}, plugin.CatalogQuery{}, true},
		{`patterns`, catalogFilter{ID: `a%`, Name: `b_`, Version: `1`, Username: `bob`, Plugin: `shell`},
			plugin.CatalogQuery{ID: `a%`, Name: `b_`, Version: `1`, User: `bob`, Plugin: `shell`}, true},
		{`status list`, catalogFilter{Status: `ACTIVE,INACTIVE`}, plugin.CatalogQuery{Statuses: []status.Status{status.Active, status.Inactive}}, true},
		{`status names in any case, with spaces`, catalogFilter{Status: ` active , Deleted,`}, plugin.CatalogQuery{Statuses: []status.Status{status.Active, status.Deleted}}, true},
		{`an unknown status is dropped`, catalogFilter{Status: `ACTIVE,NOPE`}, plugin.CatalogQuery{Statuses: []status.Status{status.Active}}, true},
		{`only unknown statuses match nothing`, catalogFilter{Status: `NOPE, GONE`}, plugin.CatalogQuery{}, false},
		{`blank status list matches everything`, catalogFilter{Status: ` , `}, plugin.CatalogQuery{}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := tt.filter.query()
			if ok != tt.wantOK {
				t.Fatalf("ok %v, want %v", ok, tt.wantOK)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}

}

// reconcileCatalog hands each store the whole config, and names the kind when a store fails.
func TestReconcileCatalog(t *testing.T) {
	h, commands, clusters := newFakeCatalog()
	h.Commands = command.Commands{`c1`: newCommand(`c1`, status.Active, `alice`, `shell`)}
	h.Clusters = cluster.Clusters{`k1`: newCluster(`k1`, status.Active, `alice`), `k2`: newCluster(`k2`, status.Inactive, `bob`)}

	if err := h.reconcileCatalog(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(commands.configured) != 1 || len(clusters.configured) != 2 {
		t.Errorf("reconciled %d commands and %d clusters, want 1 and 2", len(commands.configured), len(clusters.configured))
	}

	clusters.err = errors.New(`boom`)
	if err := h.reconcileCatalog(context.Background()); err == nil || !strings.Contains(err.Error(), `reconcile clusters: boom`) {
		t.Errorf("got %v, want the clusters' error", err)
	}
}

// Startup warns about each entry that isn't in the config but wasn't deleted, and about no other.
func TestWarnNotDeleted(t *testing.T) {
	var buf bytes.Buffer
	orig := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(orig)

	h, commands, clusters := newFakeCatalog()
	h.Commands = command.Commands{`configured`: newCommand(`configured`, status.Active, `alice`, `shell`)}
	h.Clusters = cluster.Clusters{`configured`: newCluster(`configured`, status.Active, `alice`)}
	commands.statuses = map[string]status.Status{`configured`: status.Active, `cmd-active`: status.Active, `cmd-deleted`: status.Deleted}
	clusters.statuses = map[string]status.Status{`configured`: status.Inactive, `cl-inactive`: status.Inactive, `cl-deleted`: status.Deleted}
	if err := h.loadStatuses(t.Context()); err != nil {
		t.Fatal(err)
	}

	h.warnNotDeleted()

	out := buf.String()
	for _, want := range []string{`command=cmd-active`, `cluster=cl-inactive`} {
		if !strings.Contains(out, want) {
			t.Errorf("log has no %q:\n%s", want, out)
		}
	}
	if n := strings.Count(out, `level=WARN`); n != 2 {
		t.Errorf("%d warnings, want 2:\n%s", n, out)
	}
}
