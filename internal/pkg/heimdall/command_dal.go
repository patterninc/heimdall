package heimdall

import (
	"context"
	_ "embed"
	"errors"
	"fmt"

	"github.com/patterninc/heimdall/internal/pkg/database"
	"github.com/patterninc/heimdall/pkg/object"
	"github.com/patterninc/heimdall/pkg/object/command"
	"github.com/patterninc/heimdall/pkg/plugin"
)

//go:embed queries/command/select_statuses.sql
var queryCommandStatusesSelect string

var ErrUnknownCommandID = fmt.Errorf(`unknown command_id`)

// unknownCommand turns the store's ErrNotFound into the API's error for a command.
func unknownCommand(err error) error {
	if errors.Is(err, plugin.ErrNotFound) {
		return ErrUnknownCommandID
	}
	return err
}

func (h *Heimdall) submitCommand(ctx context.Context, c *command.Command) (any, error) {

	if err := c.ValidateRouting(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBadRequest, err)
	}

	if err := h.store.Commands.Upsert(ctx, c); err != nil {
		return nil, err
	}

	return h.getCommand(ctx, &command.Command{Object: object.Object{ID: c.ID}})

}

func (h *Heimdall) getCommand(ctx context.Context, c *command.Command) (any, error) {
	r, err := h.store.Commands.Get(ctx, c.ID)
	if err != nil {
		return nil, unknownCommand(err)
	}
	return r, nil
}

func (h *Heimdall) getCommandStatus(ctx context.Context, c *command.Command) (any, error) {
	r, err := h.store.Commands.GetStatus(ctx, c.ID)
	if err != nil {
		return nil, unknownCommand(err)
	}
	return r, nil
}

func (h *Heimdall) updateCommandStatus(ctx context.Context, c *command.Command) (any, error) {
	if err := h.store.Commands.SetStatus(ctx, c.ID, c.Status, c.User); err != nil {
		return nil, unknownCommand(err)
	}
	return h.getCommandStatus(ctx, c)
}

func (h *Heimdall) getCommands(ctx context.Context, f *catalogFilter) (any, error) {

	q, ok := f.query()
	if !ok {
		return &resultset{}, nil
	}

	result, err := h.store.Commands.List(ctx, q)
	if err != nil {
		return nil, err
	}

	return &resultset{Data: result}, nil

}

func (h *Heimdall) getCommandStatuses(ctx context.Context, _ *database.Filter) (any, error) {

	return database.GetSlice(h.Database, queryCommandStatusesSelect)

}
