package heimdall

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/patterninc/heimdall/pkg/object/status"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// ErrCatalogEntryDeleted: the command or cluster is DELETED because it's no longer in the config.
// Only the config can bring it back, so its status can't be changed through the API.
var ErrCatalogEntryDeleted = fmt.Errorf(`deleted: no longer in the config`)

// reconcileCatalog makes the store's commands and clusters match the config. The config owns their
// definitions and the store owns their status: a restart keeps statuses set through the API,
// new entries start with their configured status, and entries no longer configured become DELETED
// if they're INACTIVE and have no jobs on the queue.
func (h *Heimdall) reconcileCatalog(ctx context.Context) error {
	if err := h.Store.Commands.Reconcile(ctx, slices.Collect(maps.Values(h.Commands))); err != nil {
		return fmt.Errorf("reconcile commands: %w", err)
	}
	if err := h.Store.Clusters.Reconcile(ctx, slices.Collect(maps.Values(h.Clusters))); err != nil {
		return fmt.Errorf("reconcile clusters: %w", err)
	}
	return nil
}

// warnNotDeleted names each command and cluster that isn't in the config but that startup didn't
// delete, because it's active or still has jobs. It reads the statuses loaded after the reconcile.
func (h *Heimdall) warnNotDeleted() {

	const message = `not in the config, but active or still has jobs: not deleted`

	statuses := h.statuses.current.Load()
	for id, s := range statuses.commands {
		if _, configured := h.Commands[id]; !configured && s != status.Deleted {
			slog.Warn(message, `command`, id)
		}
	}
	for id, s := range statuses.clusters {
		if _, configured := h.Clusters[id]; !configured && s != status.Deleted {
			slog.Warn(message, `cluster`, id)
		}
	}

}

// settableStatus checks a status the API was asked to set. DELETED isn't one: only the config
// removes a command or cluster.
func settableStatus(s status.Status) error {
	if s != status.Active && s != status.Inactive {
		return fmt.Errorf("%w: status must be active or inactive; a command or cluster is deleted by removing it from the config",
			ErrBadRequest)
	}
	return nil
}

// catalogFilter is the query string of GET /commands and GET /clusters. Every field but Status is
// a pattern, as SQL `like` matches: `%` matches any run of characters and `_` any one. Status is a
// comma-separated list of status names. plugin filters commands only.
type catalogFilter struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Version  string `json:"version"`
	Username string `json:"username"`
	Plugin   string `json:"plugin"`
	Status   string `json:"status"`
}

// query turns the filter into the store's query. It returns false when the filter can match
// nothing: its status list names only unknown statuses.
func (f *catalogFilter) query() (plugin.CatalogQuery, bool) {

	statuses, ok := parseStatuses(f.Status, func(name string) (s status.Status, err error) {
		return s, json.Unmarshal([]byte(strconv.Quote(name)), &s)
	})

	return plugin.CatalogQuery{
		ID: f.ID, Name: f.Name, Version: f.Version, User: f.Username, Plugin: f.Plugin, Statuses: statuses,
	}, ok

}

// parseStatuses parses a comma-separated list of status names, in any case. An unknown name
// matches no row, as it always has: it's dropped, and a list of only unknown names returns false.
func parseStatuses[T any](list string, parse func(string) (T, error)) ([]T, bool) {

	var statuses []T
	named := false
	for _, name := range strings.Split(list, `,`) {
		if name = strings.TrimSpace(name); name == `` {
			continue
		}
		named = true
		if s, err := parse(name); err == nil {
			statuses = append(statuses, s)
		}
	}

	return statuses, !named || len(statuses) > 0

}
