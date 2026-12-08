package heimdall

import (
	"context"
	_ "embed"
	"errors"
	"fmt"

	"github.com/patterninc/heimdall/internal/pkg/database"
	"github.com/patterninc/heimdall/pkg/object"
	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/plugin"
)

//go:embed queries/cluster/select_statuses.sql
var queryClusterStatusesSelect string

var ErrUnknownClusterID = fmt.Errorf(`unknown cluster_id`)

// unknownCluster turns the store's ErrNotFound into the API's error for a cluster.
func unknownCluster(err error) error {
	if errors.Is(err, plugin.ErrNotFound) {
		return ErrUnknownClusterID
	}
	return err
}

func (h *Heimdall) submitCluster(ctx context.Context, c *cluster.Cluster) (any, error) {

	if err := c.ValidateRouting(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBadRequest, err)
	}

	if err := h.store.Clusters.Upsert(ctx, c); err != nil {
		return nil, err
	}

	return h.getCluster(ctx, &cluster.Cluster{Object: object.Object{ID: c.ID}})

}

func (h *Heimdall) getCluster(ctx context.Context, c *cluster.Cluster) (any, error) {
	r, err := h.store.Clusters.Get(ctx, c.ID)
	if err != nil {
		return nil, unknownCluster(err)
	}
	return r, nil
}

func (h *Heimdall) getClusterStatus(ctx context.Context, c *cluster.Cluster) (any, error) {
	r, err := h.store.Clusters.GetStatus(ctx, c.ID)
	if err != nil {
		return nil, unknownCluster(err)
	}
	return r, nil
}

func (h *Heimdall) updateClusterStatus(ctx context.Context, c *cluster.Cluster) (any, error) {
	if err := h.store.Clusters.SetStatus(ctx, c.ID, c.Status, c.User); err != nil {
		return nil, unknownCluster(err)
	}
	return h.getClusterStatus(ctx, c)
}

func (h *Heimdall) getClusters(ctx context.Context, f *catalogFilter) (any, error) {

	q, ok := f.query()
	if !ok {
		return &resultset{}, nil
	}

	result, err := h.store.Clusters.List(ctx, q)
	if err != nil {
		return nil, err
	}

	return &resultset{Data: result}, nil

}

func (h *Heimdall) getClusterStatuses(ctx context.Context, _ *database.Filter) (any, error) {

	return database.GetSlice(h.Database, queryClusterStatusesSelect)

}
