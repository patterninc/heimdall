package storetest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/command"
	jobStatus "github.com/patterninc/heimdall/pkg/object/job/status"
	"github.com/patterninc/heimdall/pkg/object/status"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// catalogKind runs a test against commands or clusters.
type catalogKind struct {
	name      string
	reconcile func(ctx context.Context, s plugin.Storer, ids ...string) error // configure exactly ids
	purge     func(ctx context.Context, s plugin.Storer, before time.Time) error
	status    func(ctx context.Context, s plugin.Storer, id string) (status.Status, error)
	setStatus func(ctx context.Context, s plugin.Storer, id string, to status.Status) error
	fixtureID func(f *jobFixture) string // the fixture's object, which its job refers to
}

var catalogKinds = []catalogKind{
	{
		name: `command`,
		reconcile: func(ctx context.Context, s plugin.Storer, ids ...string) error {
			var configured []*command.Command
			for _, id := range ids {
				configured = append(configured, newCommand(id, status.Active, `alice`, `shell`))
			}
			return s.Commands().Reconcile(ctx, configured)
		},
		purge: func(ctx context.Context, s plugin.Storer, before time.Time) error {
			return s.Commands().PurgeDeleted(ctx, before)
		},
		status: func(ctx context.Context, s plugin.Storer, id string) (status.Status, error) {
			c, err := s.Commands().GetStatus(ctx, id)
			if err != nil {
				return 0, err
			}
			return c.Status, nil
		},
		setStatus: func(ctx context.Context, s plugin.Storer, id string, to status.Status) error {
			return s.Commands().SetStatus(ctx, id, to, `operator`)
		},
		fixtureID: func(f *jobFixture) string { return f.command },
	},
	{
		name: `cluster`,
		reconcile: func(ctx context.Context, s plugin.Storer, ids ...string) error {
			var configured []*cluster.Cluster
			for _, id := range ids {
				configured = append(configured, newCluster(id, status.Active, `alice`))
			}
			return s.Clusters().Reconcile(ctx, configured)
		},
		purge: func(ctx context.Context, s plugin.Storer, before time.Time) error {
			return s.Clusters().PurgeDeleted(ctx, before)
		},
		status: func(ctx context.Context, s plugin.Storer, id string) (status.Status, error) {
			c, err := s.Clusters().GetStatus(ctx, id)
			if err != nil {
				return 0, err
			}
			return c.Status, nil
		},
		setStatus: func(ctx context.Context, s plugin.Storer, id string, to status.Status) error {
			return s.Clusters().SetStatus(ctx, id, to, `operator`)
		},
		fixtureID: func(f *jobFixture) string { return f.cluster },
	},
}

// testCatalogReconcileKeepsInUse: a command or cluster that isn't configured stays as it is while it's
// ACTIVE or has a job on the queue, and becomes DELETED once neither is true.
func (st *suite) testCatalogReconcileKeepsInUse(t *testing.T) {
	for _, k := range catalogKinds {
		t.Run(k.name, func(t *testing.T) {
			ctx := context.Background()
			f := st.newJobFixture(t)
			s := st.store(t)
			id, other := k.fixtureID(f), uniqueID(k.name[:2])

			mustNil(t, k.reconcile(ctx, s, other))
			wantStatus(t, k, s, id, status.Active, nil) // active, no jobs

			j := f.insert(t, f.newJob(uniqueID(`job`), jobStatus.New, `alice`))
			mustNil(t, k.setStatus(ctx, s, id, status.Inactive))
			mustNil(t, k.reconcile(ctx, s, other))
			wantStatus(t, k, s, id, status.Inactive, nil) // inactive, a job queued

			f.fx.SetLease(t, j.SystemID, Lease{State: Claimed, Agent: `agent-a`})
			mustNil(t, k.reconcile(ctx, s, other))
			wantStatus(t, k, s, id, status.Inactive, nil) // inactive, the job running

			j.Status = jobStatus.Succeeded
			mustNil(t, f.jobs.Finish(ctx, `agent-a`, j))
			mustNil(t, k.reconcile(ctx, s, other))
			wantStatus(t, k, s, id, status.Deleted, nil) // inactive, no jobs left
		})
	}
}

// testCatalogPurgeDeleted: PurgeDeleted deletes a DELETED command or cluster that became DELETED
// before the cutoff and that no job refers to. It keeps one a job ran on, one still configured, and
// one deleted after the cutoff. A purged one that comes back into the config is recorded afresh.
func (st *suite) testCatalogPurgeDeleted(t *testing.T) {
	for _, k := range catalogKinds {
		t.Run(k.name, func(t *testing.T) {
			ctx := context.Background()
			f := st.newJobFixture(t)
			s := st.store(t)
			ran := f.newJob(uniqueID(`job`), jobStatus.Succeeded, `alice`)
			ran.IsSync = true // off the queue, so it doesn't keep the fixture's from being deleted
			j := f.insert(t, ran)
			used, free, kept := k.fixtureID(f), uniqueID(k.name[:2]), uniqueID(k.name[:2])

			mustNil(t, k.reconcile(ctx, s, used, free, kept))
			mustNil(t, k.setStatus(ctx, s, used, status.Inactive))
			mustNil(t, k.setStatus(ctx, s, free, status.Inactive))
			mustNil(t, k.reconcile(ctx, s, kept)) // used and free become DELETED

			// deleted after this cutoff: too recent to purge
			mustNil(t, k.purge(ctx, s, time.Now().Add(-time.Hour)))
			wantStatus(t, k, s, free, status.Deleted, nil)

			mustNil(t, k.purge(ctx, s, time.Now().Add(time.Minute)))
			wantStatus(t, k, s, free, 0, plugin.ErrNotFound)
			wantStatus(t, k, s, used, status.Deleted, nil)
			wantStatus(t, k, s, kept, status.Active, nil)
			if got := f.get(t, j.ID); got.CommandID != f.command || got.ClusterID != f.cluster {
				t.Errorf("job's command and cluster: %s, %s; want %s, %s", got.CommandID, got.ClusterID, f.command, f.cluster)
			}

			mustNil(t, k.reconcile(ctx, s, kept, free))
			wantStatus(t, k, s, free, status.Active, nil)
		})
	}
}

func wantStatus(t *testing.T, k catalogKind, s plugin.Storer, id string, want status.Status, wantErr error) {
	t.Helper()
	got, err := k.status(context.Background(), s, id)
	if wantErr != nil {
		if !errors.Is(err, wantErr) {
			t.Errorf("%s %s: got error %v, want %v", k.name, id, err, wantErr)
		}
		return
	}
	if err != nil || got != want {
		t.Errorf("%s %s: status %v (error %v), want %v", k.name, id, got, err, want)
	}
}

func mustNil(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
