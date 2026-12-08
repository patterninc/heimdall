package heimdall

import (
	"context"
	"testing"

	"github.com/patterninc/heimdall/pkg/object"
	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/command"
	"github.com/patterninc/heimdall/pkg/object/status"
)

// Config owns what commands and clusters exist and how they're defined; the
// database owns their status. These wants pin the startup reconcile between the two.
//
// syncCatalog does what start() does today: upsert every configured command and cluster. Once
// that split exists, it becomes a call to the reconcile, along the lines of:
//
//	// reconcileCatalog upserts configured definitions, inserts status for new rows only,
//	// marks rows no longer in config DELETED, and revives configured rows that were DELETED.
//	func (h *Heimdall) reconcileCatalog(ctx context.Context) error

func syncCatalog(t *testing.T, h *Heimdall) {
	t.Helper()
	for _, c := range h.Commands {
		if err := h.Store.Commands.Upsert(context.Background(), c); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range h.Clusters {
		if err := h.Store.Clusters.Upsert(context.Background(), c); err != nil {
			t.Fatal(err)
		}
	}
}

// catalogKind runs the same reconcile wants against commands and clusters.
type catalogKind struct {
	name      string
	configure func(h *Heimdall, id string) // add id to the config, ACTIVE
	remove    func(h *Heimdall, id string) // drop id from the config
	setStatus func(ctx context.Context, h *Heimdall, id string, s status.Status) error
	getStatus func(ctx context.Context, h *Heimdall, id string) (status.Status, error)
}

var catalogKinds = []catalogKind{
	{
		name: `command`,
		configure: func(h *Heimdall, id string) {
			if h.Commands == nil {
				h.Commands = command.Commands{}
			}
			h.Commands[id] = newCommand(id, status.Active, `config`, `ping`)
		},
		remove: func(h *Heimdall, id string) { delete(h.Commands, id) },
		setStatus: func(ctx context.Context, h *Heimdall, id string, s status.Status) error {
			_, err := h.updateCommandStatus(ctx, &command.Command{Object: object.Object{ID: id, User: `operator`}, Status: s})
			return err
		},
		getStatus: func(ctx context.Context, h *Heimdall, id string) (status.Status, error) {
			r, err := h.getCommandStatus(ctx, &command.Command{Object: object.Object{ID: id}})
			if err != nil {
				return 0, err
			}
			return r.(*command.Command).Status, nil
		},
	},
	{
		name: `cluster`,
		configure: func(h *Heimdall, id string) {
			if h.Clusters == nil {
				h.Clusters = cluster.Clusters{}
			}
			h.Clusters[id] = newCluster(id, status.Active, `config`)
		},
		remove: func(h *Heimdall, id string) { delete(h.Clusters, id) },
		setStatus: func(ctx context.Context, h *Heimdall, id string, s status.Status) error {
			_, err := h.updateClusterStatus(ctx, &cluster.Cluster{Object: object.Object{ID: id, User: `operator`}, Status: s})
			return err
		},
		getStatus: func(ctx context.Context, h *Heimdall, id string) (status.Status, error) {
			r, err := h.getClusterStatus(ctx, &cluster.Cluster{Object: object.Object{ID: id}})
			if err != nil {
				return 0, err
			}
			return r.(*cluster.Cluster).Status, nil
		},
	},
}

func wantStatus(t *testing.T, ctx context.Context, h *Heimdall, k catalogKind, id string, want status.Status, when string) {
	t.Helper()
	got, err := k.getStatus(ctx, h, id)
	if err != nil {
		t.Fatalf("%s: %v", when, err)
	}
	if got != want {
		t.Errorf("%s: status %v, want %v", when, got, want)
	}
}

// WHAT: the startup reconcile inserts a status for new rows only and never overwrites an
// existing one: `on conflict ... do update set` leaves <kind>_status_id out of its list.
//
// WHY: status is the operator's drain lever. Today every restart upserts the config status over
// it, so a cluster drained during an incident silently comes back the next time any replica
// restarts.
func TestWantStartupKeepsDBStatus(t *testing.T) {
	t.Skip("want: a restart keeps a status set through the API")
	for _, k := range catalogKinds {
		t.Run(k.name, func(t *testing.T) {
			ctx := context.Background()
			h := newDAL(t)
			id := uniqueID(k.name[:2])

			k.configure(h, id)
			syncCatalog(t, h)
			if err := k.setStatus(ctx, h, id, status.Inactive); err != nil {
				t.Fatal(err)
			}

			syncCatalog(t, h) // a restart
			wantStatus(t, ctx, h, k, id, status.Inactive, `after restart`)
		})
	}
}

// WHAT: the reconcile marks rows that are no longer in config DELETED, and revives a DELETED row
// that comes back into config with its config status. The status API refuses to change a
// DELETED row (409, with a new ErrCatalogEntryDeleted): only config can bring it back.
//
// WHY: today a command removed from config stays ACTIVE in the database forever, listed but
// unrunnable. INACTIVE can't stand in for "gone", because it's the drain lever an operator can
// flip back; a command with no config has no plugin handler to run.
func TestWantRemovedFromConfigMarkedDeleted(t *testing.T) {
	t.Skip("want: rows removed from config become DELETED; config can revive them")
	for _, k := range catalogKinds {
		t.Run(k.name, func(t *testing.T) {
			ctx := context.Background()
			h := newDAL(t)
			id := uniqueID(k.name[:2])

			k.configure(h, id)
			syncCatalog(t, h)

			k.remove(h, id)
			syncCatalog(t, h)
			wantStatus(t, ctx, h, k, id, status.Deleted, `removed from config`)

			if err := k.setStatus(ctx, h, id, status.Active); err == nil {
				t.Error("status API reactivated a DELETED row; want an error")
			}

			k.configure(h, id)
			syncCatalog(t, h)
			wantStatus(t, ctx, h, k, id, status.Active, `back in config`)
		})
	}
}
