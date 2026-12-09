package heimdall

import (
	"context"
	"errors"
	"fmt"

	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/status"
	"github.com/patterninc/heimdall/pkg/plugin"
)

var ErrUnknownClusterID = fmt.Errorf(`unknown cluster_id`)

// unknownCluster turns the store's ErrNotFound and ErrDeleted into the API's errors for a cluster.
func unknownCluster(err error) error {
	switch {
	case errors.Is(err, plugin.ErrNotFound):
		return ErrUnknownClusterID
	case errors.Is(err, plugin.ErrDeleted):
		return fmt.Errorf("%w: %w", ErrCatalogEntryDeleted, err)
	}
	return err
}

func (h *Heimdall) getCluster(ctx context.Context, c *cluster.Cluster) (any, error) {
	r, err := h.Store.Clusters.Get(ctx, c.ID)
	if err != nil {
		return nil, unknownCluster(err)
	}
	return r, nil
}

func (h *Heimdall) getClusterStatus(ctx context.Context, c *cluster.Cluster) (any, error) {
	r, err := h.Store.Clusters.GetStatus(ctx, c.ID)
	if err != nil {
		return nil, unknownCluster(err)
	}
	return r, nil
}

func (h *Heimdall) updateClusterStatus(ctx context.Context, c *cluster.Cluster) (any, error) {
	if !h.Admins.has(getCaller(ctx)) {
		return nil, ErrAdminOnly
	}
	if err := settableStatus(c.Status); err != nil {
		return nil, err
	}
	if err := h.Store.Clusters.SetStatus(ctx, c.ID, c.Status, c.User); err != nil {
		return nil, unknownCluster(err)
	}
	return h.getClusterStatus(ctx, c)
}

func (h *Heimdall) getClusters(ctx context.Context, f *catalogFilter) (any, error) {

	q, ok := f.query()
	if !ok {
		return &resultset{}, nil
	}

	result, err := h.Store.Clusters.List(ctx, q)
	if err != nil {
		return nil, err
	}

	return &resultset{Data: result}, nil

}

func (h *Heimdall) getClusterStatuses(context.Context, *struct{}) (any, error) {
	return status.Names(), nil
}
