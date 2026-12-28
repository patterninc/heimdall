package heimdall

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/command"
	"github.com/patterninc/heimdall/pkg/object/status"
)

// statusRefreshInterval is how long a status set through the API may take to reach this replica's
// routing and health checks.
const statusRefreshInterval = 5 * time.Second

var (
	telemetryStatusCacheRun = telemetryPackage.Method(`statusCacheRun`)
)

// statusLoader reads the status of every command or cluster the store has, by id.
type statusLoader func(context.Context) (map[string]status.Status, error)

type statusSnapshot struct {
	commands, clusters map[string]status.Status
}

// statusCache is this replica's copy of the statuses the database owns, so routing doesn't read the
// database on every job. It's loaded at startup and refreshed in the background; a refresh that
// fails keeps the last copy.
type statusCache struct {
	commands, clusters statusLoader
	current            atomic.Pointer[statusSnapshot]
}

func newStatusCache(commands, clusters statusLoader) *statusCache {
	return &statusCache{commands: commands, clusters: clusters}
}

// refresh loads every status and swaps the copy in one step. On error it keeps the copy it had.
func (c *statusCache) refresh(ctx context.Context) error {

	commands, err := c.commands(ctx)
	if err != nil {
		return fmt.Errorf("command statuses: %w", err)
	}
	clusters, err := c.clusters(ctx)
	if err != nil {
		return fmt.Errorf("cluster statuses: %w", err)
	}

	c.current.Store(&statusSnapshot{commands: commands, clusters: clusters})
	return nil

}

// run refreshes the copy every interval until ctx is done. Failures are logged and counted; routing
// keeps the last copy meanwhile.
func (c *statusCache) run(ctx context.Context, interval time.Duration) {

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			start := time.Now()
			err := c.refresh(ctx)
			telemetryStatusCacheRun.Latency(start)
			if err != nil {
				telemetryStatusCacheRun.Error("refresh")
				continue
			}
			telemetryStatusCacheRun.Success()
		}
	}

}

// command returns a command's status: configured before the first load, and DELETED when the store
// no longer has it.
func (c *statusCache) command(id string, configured status.Status) status.Status {
	return c.lookup(func(s *statusSnapshot) map[string]status.Status { return s.commands }, id, configured)
}

// cluster returns a cluster's status, as command does.
func (c *statusCache) cluster(id string, configured status.Status) status.Status {
	return c.lookup(func(s *statusSnapshot) map[string]status.Status { return s.clusters }, id, configured)
}

func (c *statusCache) lookup(kind func(*statusSnapshot) map[string]status.Status, id string, configured status.Status) status.Status {
	if c == nil {
		return configured
	}
	snapshot := c.current.Load()
	if snapshot == nil {
		return configured
	}
	if s, ok := kind(snapshot)[id]; ok {
		return s
	}
	// startup records every configured entry before the first load, so a missing one was purged:
	// a job for it couldn't be stored
	return status.Deleted
}

// commandActive reports whether jobs may be routed to the command, by its current status.
func (h *Heimdall) commandActive(c *command.Command) bool {
	return h.statuses.command(c.ID, c.Status) == status.Active
}

// clusterActive reports whether jobs may be routed to the cluster, by its current status.
func (h *Heimdall) clusterActive(c *cluster.Cluster) bool {
	return h.statuses.cluster(c.ID, c.Status) == status.Active
}

// loadStatuses builds the status cache and fills it before heimdall serves anything, so a replica
// never routes on the config's statuses. It keeps the cache fresh until ctx is done.
func (h *Heimdall) loadStatuses(ctx context.Context) error {

	h.statuses = newStatusCache(h.Store.Commands.Statuses, h.Store.Clusters.Statuses)
	if err := h.statuses.refresh(ctx); err != nil {
		return fmt.Errorf("load statuses: %w", err)
	}
	go h.statuses.run(ctx, statusRefreshInterval)
	return nil

}
