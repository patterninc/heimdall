package heimdall

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/command"
	"github.com/patterninc/heimdall/pkg/object/job"
	"github.com/patterninc/heimdall/pkg/object/status"
)

func loaderOf(statuses map[string]status.Status, err error) statusLoader {
	return func(context.Context) (map[string]status.Status, error) { return statuses, err }
}

// The cache answers with the configured status until it's loaded. Once loaded, the store has the last
// word: an id it doesn't have was purged, so it's DELETED whatever the config says.
func TestStatusCacheLookup(t *testing.T) {

	loaded := newStatusCache(loaderOf(map[string]status.Status{`c1`: status.Inactive}, nil), loaderOf(nil, nil))
	if err := loaded.refresh(context.Background()); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name  string
		cache *statusCache
		id    string
		want  status.Status
	}{
		{`no cache`, nil, `c1`, status.Active},
		{`not loaded yet`, newStatusCache(nil, nil), `c1`, status.Active},
		{`purged`, loaded, `c2`, status.Deleted},
		{`known id`, loaded, `c1`, status.Inactive},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.cache.command(tt.id, status.Active); got != tt.want {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}

}

// A refresh that fails keeps the copy the cache had, so a database blip doesn't change routing.
func TestStatusCacheKeepsLastCopyOnError(t *testing.T) {

	var fail atomic.Bool
	commands := func(context.Context) (map[string]status.Status, error) {
		if fail.Load() {
			return nil, errors.New(`boom`)
		}
		return map[string]status.Status{`c1`: status.Inactive}, nil
	}
	c := newStatusCache(commands, loaderOf(map[string]status.Status{`k1`: status.Inactive}, nil))
	if err := c.refresh(context.Background()); err != nil {
		t.Fatal(err)
	}

	fail.Store(true)
	if err := c.refresh(context.Background()); err == nil || !strings.Contains(err.Error(), `command statuses: boom`) {
		t.Errorf("refresh: %v, want the commands' error", err)
	}
	if got := c.command(`c1`, status.Active); got != status.Inactive {
		t.Errorf("command after a failed refresh: %v, want INACTIVE kept", got)
	}
	if got := c.cluster(`k1`, status.Active); got != status.Inactive {
		t.Errorf("cluster after a failed refresh: %v, want INACTIVE kept", got)
	}

}

// run picks up status changes on every tick, and stops when its context is done.
func TestStatusCacheRunRefreshesUntilDone(t *testing.T) {

	var current atomic.Int32
	current.Store(int32(status.Active))
	commands := func(context.Context) (map[string]status.Status, error) {
		return map[string]status.Status{`c1`: status.Status(current.Load())}, nil
	}
	c := newStatusCache(commands, loaderOf(nil, nil))

	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		c.run(ctx, 5*time.Millisecond)
		close(stopped)
	}()

	current.Store(int32(status.Inactive))
	waitUntil(t, func() bool { return c.command(`c1`, status.Active) == status.Inactive })

	cancel()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("still refreshing after its context was done")
	}

}

// loadStatuses fills the cache from the store before heimdall serves anything, and fails startup
// when it can't.
func TestLoadStatuses(t *testing.T) {

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	h, commands, clusters := newFakeCatalog()
	commands.statuses = map[string]status.Status{`c1`: status.Inactive}
	clusters.statuses = map[string]status.Status{`k1`: status.Inactive}
	if err := h.loadStatuses(ctx); err != nil {
		t.Fatal(err)
	}
	if !(h.statuses.command(`c1`, status.Active) == status.Inactive && h.statuses.cluster(`k1`, status.Active) == status.Inactive) {
		t.Error("statuses not loaded from the store")
	}

	h, _, clusters = newFakeCatalog()
	clusters.err = errors.New(`boom`)
	if err := h.loadStatuses(ctx); err == nil || !strings.Contains(err.Error(), `load statuses: cluster statuses: boom`) {
		t.Errorf("got %v, want the clusters' error", err)
	}

}

// routable is a command and a cluster that match each other and the criteria used below.
func routable(commandStatus, clusterStatus status.Status) (command.Commands, cluster.Clusters) {
	cmd := newCommand(`c1`, commandStatus, `alice`, `shell`)
	cl := newCluster(`k1`, clusterStatus, `alice`)
	cl.Tags = tags(`a`, `b`, `x`) // the command's cluster_tags are x
	cl.HealthCheck = true
	return command.Commands{`c1`: cmd}, cluster.Clusters{`k1`: cl}
}

// Routing and health checks go by the status the database holds, through the cache, not the one
// the config started with: draining a command or a cluster through the API stops new jobs and
// probes, and reactivating it brings them back.
func TestRoutingUsesCurrentStatus(t *testing.T) {

	tests := []struct {
		name                         string
		commandConfig, clusterConfig status.Status
		commandNow, clusterNow       map[string]status.Status
		wantRouted                   bool
	}{
		{`active everywhere`, status.Active, status.Active,
			map[string]status.Status{`c1`: status.Active}, map[string]status.Status{`k1`: status.Active}, true},
		{`cluster drained through the API`, status.Active, status.Active,
			map[string]status.Status{`c1`: status.Active}, map[string]status.Status{`k1`: status.Inactive}, false},
		{`command drained through the API`, status.Active, status.Active,
			map[string]status.Status{`c1`: status.Inactive}, map[string]status.Status{`k1`: status.Active}, false},
		{`cluster purged from the store`, status.Active, status.Active,
			map[string]status.Status{`c1`: status.Active}, nil, false},
		{`command purged from the store`, status.Active, status.Active,
			nil, map[string]status.Status{`k1`: status.Active}, false},
		{`reactivated through the API`, status.Inactive, status.Inactive,
			map[string]status.Status{`c1`: status.Active}, map[string]status.Status{`k1`: status.Active}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := &Heimdall{}
			h.Commands, h.Clusters = routable(tt.commandConfig, tt.clusterConfig)
			h.statuses = newStatusCache(loaderOf(tt.commandNow, nil), loaderOf(tt.clusterNow, nil))
			if err := h.statuses.refresh(context.Background()); err != nil {
				t.Fatal(err)
			}

			_, _, err := h.resolveJob(context.Background(), &job.Job{CommandCriteria: tags(`a`), ClusterCriteria: tags(`a`)})
			if routed := err == nil; routed != tt.wantRouted {
				t.Errorf("job routed: %v (%v), want %v", routed, err, tt.wantRouted)
			}
			if probed := len(h.resolveClusterProbes()) == 1; probed != tt.wantRouted {
				t.Errorf("cluster probed: %v, want %v", probed, tt.wantRouted)
			}
			if probed := h.resolveProbeForCluster(h.Clusters[`k1`]) != nil; probed != tt.wantRouted {
				t.Errorf("single cluster probed: %v, want %v", probed, tt.wantRouted)
			}
		})
	}

}
