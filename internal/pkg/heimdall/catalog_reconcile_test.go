package heimdall

import (
	"context"
	"errors"
	"testing"

	"github.com/patterninc/heimdall/pkg/object"
	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/command"
	"github.com/patterninc/heimdall/pkg/object/status"
)

// Config owns what commands and clusters exist and how they're defined; the database owns their
// status. These tests pin the startup reconcile between the two, against the real store.

// syncCatalog does what every start does.
func syncCatalog(t *testing.T, h *Heimdall) {
	t.Helper()
	if err := h.reconcileCatalog(context.Background()); err != nil {
		t.Fatal(err)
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

// The startup reconcile inserts a status for new rows only and never overwrites an existing one.
// Status is the operator's drain lever: every restart used to upsert the config status over it, so
// a cluster drained during an incident silently came back the next time any replica restarted.
func TestStartupKeepsDBStatus(t *testing.T) {
	for _, k := range catalogKinds {
		t.Run(k.name, func(t *testing.T) {
			ctx := asCaller(`operator`)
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

// The reconcile leaves a row that is no longer in config alone while it's ACTIVE, because another
// instance's config may still have it, marks it DELETED once it's INACTIVE, and revives a DELETED row
// that comes back into config with its config status. The status API refuses to change a DELETED row
// (409): only config can bring it back. A command removed from config used to stay ACTIVE forever,
// listed but unrunnable; INACTIVE can't stand in for "gone", because it's the drain lever an
// operator flips back, and a command with no config has no plugin handler to run.
func TestRemovedFromConfigMarkedDeleted(t *testing.T) {
	for _, k := range catalogKinds {
		t.Run(k.name, func(t *testing.T) {
			ctx := asCaller(`operator`)
			h := newDAL(t)
			id := uniqueID(k.name[:2])

			k.configure(h, id)
			syncCatalog(t, h)

			k.remove(h, id)
			syncCatalog(t, h)
			wantStatus(t, ctx, h, k, id, status.Active, `removed from config while active`)

			if err := k.setStatus(ctx, h, id, status.Inactive); err != nil {
				t.Fatal(err)
			}
			syncCatalog(t, h)
			wantStatus(t, ctx, h, k, id, status.Deleted, `removed from config while inactive`)

			if err := k.setStatus(ctx, h, id, status.Active); !errors.Is(err, ErrCatalogEntryDeleted) {
				t.Errorf("status API on a DELETED row: got %v, want %v", err, ErrCatalogEntryDeleted)
			}

			k.configure(h, id)
			syncCatalog(t, h)
			wantStatus(t, ctx, h, k, id, status.Active, `back in config`)
		})
	}
}
