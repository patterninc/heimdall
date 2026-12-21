package heimdall

import (
	"context"
	"errors"
	"fmt"

	"github.com/patterninc/heimdall/pkg/object/command"
	"github.com/patterninc/heimdall/pkg/object/status"
	"github.com/patterninc/heimdall/pkg/plugin"
)

var ErrUnknownCommandID = fmt.Errorf(`unknown command_id`)

// unknownCommand turns the store's ErrNotFound and ErrDeleted into the API's errors for a command.
func unknownCommand(err error) error {
	switch {
	case errors.Is(err, plugin.ErrNotFound):
		return ErrUnknownCommandID
	case errors.Is(err, plugin.ErrDeleted):
		return fmt.Errorf("%w: %w", ErrCatalogEntryDeleted, err)
	}
	return err
}

func (h *Heimdall) getCommand(ctx context.Context, c *command.Command) (any, error) {
	r, err := h.Store.Commands.Get(ctx, c.ID)
	if err != nil {
		return nil, unknownCommand(err)
	}
	if !h.Admins.has(getCaller(ctx)) {
		return commandWithoutContext(r), nil
	}
	return r, nil
}

// commandWithoutContext returns a copy of c without its context, for a caller who isn't an admin.
// It never changes c: a store may hand out shared values.
func commandWithoutContext(c *command.Command) *command.Command {
	cp := *c
	cp.Context = nil
	return &cp
}

func (h *Heimdall) getCommandStatus(ctx context.Context, c *command.Command) (any, error) {
	r, err := h.Store.Commands.GetStatus(ctx, c.ID)
	if err != nil {
		return nil, unknownCommand(err)
	}
	return r, nil
}

func (h *Heimdall) updateCommandStatus(ctx context.Context, c *command.Command) (any, error) {
	if !h.Admins.has(getCaller(ctx)) {
		return nil, ErrAdminOnly
	}
	if err := settableStatus(c.Status); err != nil {
		return nil, err
	}
	if err := h.Store.Commands.SetStatus(ctx, c.ID, c.Status, c.User); err != nil {
		return nil, unknownCommand(err)
	}
	return h.getCommandStatus(ctx, c)
}

func (h *Heimdall) getCommands(ctx context.Context, f *catalogFilter) (any, error) {

	q, ok := f.query()
	if !ok {
		return &resultset{}, nil
	}

	result, err := h.Store.Commands.List(ctx, q)
	if err != nil {
		return nil, err
	}

	if !h.Admins.has(getCaller(ctx)) {
		stripped := make([]*command.Command, len(result))
		for i, c := range result {
			stripped[i] = commandWithoutContext(c)
		}
		result = stripped
	}

	return &resultset{Data: result}, nil

}

func (h *Heimdall) getCommandStatuses(context.Context, *struct{}) (any, error) {
	return status.Names(), nil
}
