package heimdall

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"testing"

	"github.com/babourine/x/pkg/set"

	heimdallContext "github.com/patterninc/heimdall/pkg/context"
	"github.com/patterninc/heimdall/pkg/object"
	"github.com/patterninc/heimdall/pkg/object/command"
	"github.com/patterninc/heimdall/pkg/object/status"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// The command and cluster handler tests mirror each other (same tests, same cases): the two must
// behave the same. They run against a fake store; the store's behaviour is tested in its package.

func newCommand(id string, s status.Status, user, plugin string) *command.Command {
	return &command.Command{
		Object: object.Object{
			ID: id, Name: id, Version: `1`, User: user, Description: `first`,
			Tags:    tags(`a`, `b`),
			Context: &heimdallContext.Context{`k`: `v`},
		},
		Status:      s,
		Plugin:      plugin,
		ClusterTags: tags(`x`),
	}
}

// TestCommandHandlersMapStoreErrors: the store's ErrNotFound is the API's unknown command_id, and
// any other store error reaches the caller unchanged.
func TestCommandHandlersMapStoreErrors(t *testing.T) {

	ctx := asCaller(`bob`)
	c := &command.Command{Object: object.Object{ID: `c1`, User: `bob`}, Status: status.Inactive}
	boom := errors.New(`boom`)

	handlers := []struct {
		name string
		call func(h *Heimdall) (any, error)
	}{
		{`get`, func(h *Heimdall) (any, error) { return h.getCommand(ctx, c) }},
		{`get status`, func(h *Heimdall) (any, error) { return h.getCommandStatus(ctx, c) }},
		{`update status`, func(h *Heimdall) (any, error) { return h.updateCommandStatus(ctx, c) }},
	}
	storeErrors := []struct {
		name string
		err  error
		want error
	}{
		{`not found`, fmt.Errorf("%w: command c1", plugin.ErrNotFound), ErrUnknownCommandID},
		{`deleted`, fmt.Errorf("%w: command c1", plugin.ErrDeleted), ErrCatalogEntryDeleted},
		{`other`, boom, boom},
	}
	for _, hd := range handlers {
		for _, se := range storeErrors {
			t.Run(hd.name+`/`+se.name, func(t *testing.T) {
				h, commands, _ := newFakeCatalog()
				commands.err = se.err
				if _, err := hd.call(h); !errors.Is(err, se.want) {
					t.Errorf("got error %v, want %v", err, se.want)
				}
			})
		}
	}

}

// TestUpdateCommandStatus passes the id, new status and user to the store, then returns the
// status as the store reads it back.
func TestUpdateCommandStatus(t *testing.T) {

	h, commands, _ := newFakeCatalog()
	commands.item = &command.Command{Status: status.Inactive}

	got, err := h.updateCommandStatus(asCaller(`bob`),
		&command.Command{Object: object.Object{ID: `c1`, User: `bob`}, Status: status.Inactive})
	if err != nil {
		t.Fatal(err)
	}

	if s := commands.status; s.id != `c1` || s.to != status.Inactive || s.user != `bob` {
		t.Errorf("set status %+v, want c1, %v, bob", s, status.Inactive)
	}
	if want := []string{`SetStatus`, `GetStatus`}; !reflect.DeepEqual(commands.calls, want) {
		t.Errorf("store calls %v, want %v", commands.calls, want)
	}
	if got != commands.item {
		t.Errorf("returned %v, want the store's status", got)
	}

}

// The API sets a command ACTIVE or INACTIVE, never DELETED (only the config removes one) and never no
// status at all; neither reaches the store.
func TestUpdateCommandStatusRefuses(t *testing.T) {
	for _, s := range []status.Status{status.Deleted, 0} {
		h, commands, _ := newFakeCatalog()
		_, err := h.updateCommandStatus(asCaller(`bob`), &command.Command{Object: object.Object{ID: `x1`, User: `bob`}, Status: s})
		if !errors.Is(err, ErrBadRequest) {
			t.Errorf("status %d: got error %v, want %v", s, err, ErrBadRequest)
		}
		if len(commands.calls) > 0 {
			t.Errorf("status %d: store calls %v, want none", s, commands.calls)
		}
	}
}

// TestGetCommands turns the query string into the store's query and wraps the result. A status
// list of only unknown names matches nothing, without asking the store.
func TestGetCommands(t *testing.T) {

	listed := []*command.Command{newCommand(`c1`, status.Active, `alice`, `shell`)}
	boom := errors.New(`boom`)

	tests := []struct {
		name      string
		filter    catalogFilter
		storeErr  error
		wantQuery plugin.CatalogQuery
		wantErr   error
		wantCalls []string
	}{
		{
			name:      `every filter`,
			filter:    catalogFilter{ID: `c%`, Name: `n%`, Version: `1`, Username: `bob`, Plugin: `shell`, Status: `active, INACTIVE`},
			wantQuery: plugin.CatalogQuery{ID: `c%`, Name: `n%`, Version: `1`, User: `bob`, Plugin: `shell`, Statuses: []status.Status{status.Active, status.Inactive}},
			wantCalls: []string{`List`},
		},
		{name: `no filter`, wantCalls: []string{`List`}},
		{name: `only unknown statuses`, filter: catalogFilter{Status: `GONE`}},
		{name: `store fails`, storeErr: boom, wantErr: boom, wantCalls: []string{`List`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, commands, _ := newFakeCatalog()
			commands.items, commands.err = listed, tt.storeErr

			got, err := h.getCommands(asCaller(`bob`), &tt.filter) // no admins section: bob sees context
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("got error %v, want %v", err, tt.wantErr)
			}
			if !reflect.DeepEqual(commands.calls, tt.wantCalls) {
				t.Errorf("store calls %v, want %v", commands.calls, tt.wantCalls)
			}
			if tt.wantErr != nil {
				return
			}
			if tt.wantCalls == nil {
				if rs, ok := got.(*resultset); !ok || rs.Data != nil {
					t.Errorf("returned %#v, want an empty resultset", got)
				}
				return
			}
			if !reflect.DeepEqual(commands.query, tt.wantQuery) {
				t.Errorf("query %+v, want %+v", commands.query, tt.wantQuery)
			}
			if rs, ok := got.(*resultset); !ok || !reflect.DeepEqual(rs.Data, listed) {
				t.Errorf("returned %#v, want a resultset of the store's commands", got)
			}
		})
	}

}

// TestCommandStatuses lists every command status by name, sorted: the API's answer needs no database.
func TestCommandStatuses(t *testing.T) {
	res, err := (&Heimdall{}).getCommandStatuses(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}

	want := []string{`ACTIVE`, `DELETED`, `INACTIVE`}
	if !reflect.DeepEqual(res, want) {
		t.Errorf("got %v, want %v", res, want)
	}
}

// Only an admin sets a command's status; anyone else gets 403 and the store isn't asked. Without
// an admins section every identified caller is an admin; an empty one names nobody.
func TestCommandStatusNeedsAdmin(t *testing.T) {
	admins := &Admins{Users: *set.New([]string{`root`}), Groups: *set.New([]string{`ops`})}
	tests := []struct {
		name       string
		admins     *Admins
		ctx        context.Context
		wantStatus int // 0: no error
	}{
		{`admin by user`, admins, asCaller(`root`), 0},
		{`admin by group`, admins, asCaller(`dave`, `data`, `ops`), 0},
		{`another user`, admins, asCaller(`mallory`), http.StatusForbidden},
		{`another user in another group`, admins, asCaller(`mallory`, `data`), http.StatusForbidden},
		{`empty admins section`, &Admins{}, asCaller(`root`), http.StatusForbidden},
		{`no admins section`, nil, asCaller(`mallory`), 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, commands, _ := newFakeCatalog()
			h.Admins = tt.admins
			commands.item = &command.Command{Status: status.Inactive}

			_, err := h.updateCommandStatus(tt.ctx, &command.Command{Object: object.Object{ID: `x1`}, Status: status.Inactive})
			if got := statusOf(err); got != tt.wantStatus {
				t.Fatalf("got error %v (status %d), want status %d", err, got, tt.wantStatus)
			}
			if tt.wantStatus != 0 && len(commands.calls) > 0 {
				t.Errorf("store calls %v, want none", commands.calls)
			}
		})
	}
}

// Only an admin sees a command's context, from get and from list; anyone else gets the same
// command without it, and the store's value keeps its context. Without an admins section every
// identified caller is an admin; an anonymous caller never is.
func TestCommandContextOnlyForAdmins(t *testing.T) {
	admins := &Admins{Users: *set.New([]string{`root`}), Groups: *set.New([]string{`ops`})}
	tests := []struct {
		name        string
		admins      *Admins
		ctx         context.Context
		wantContext bool
	}{
		{`admin by user`, admins, asCaller(`root`), true},
		{`admin by group`, admins, asCaller(`dave`, `data`, `ops`), true},
		{`another user`, admins, asCaller(`mallory`), false},
		{`anonymous`, admins, context.Background(), false},
		{`empty admins section`, &Admins{}, asCaller(`root`), false},
		{`no admins section`, nil, asCaller(`mallory`), true},
		{`no admins section, anonymous`, nil, context.Background(), false},
	}
	reads := []struct {
		name string
		call func(h *Heimdall, ctx context.Context) (*command.Command, error)
	}{
		{`get`, func(h *Heimdall, ctx context.Context) (*command.Command, error) {
			r, err := h.getCommand(ctx, &command.Command{Object: object.Object{ID: `c1`}})
			if err != nil {
				return nil, err
			}
			return r.(*command.Command), nil
		}},
		{`list`, func(h *Heimdall, ctx context.Context) (*command.Command, error) {
			r, err := h.getCommands(ctx, &catalogFilter{})
			if err != nil {
				return nil, err
			}
			data := r.(*resultset).Data.([]*command.Command)
			if len(data) != 1 {
				return nil, fmt.Errorf("listed %d commands, want 1", len(data))
			}
			return data[0], nil
		}},
	}
	for _, tt := range tests {
		for _, rd := range reads {
			t.Run(tt.name+`/`+rd.name, func(t *testing.T) {
				stored := newCommand(`c1`, status.Active, `alice`, `shell`)
				h, commands, _ := newFakeCatalog()
				h.Admins = tt.admins
				commands.item, commands.items = stored, []*command.Command{stored}

				got, err := rd.call(h, tt.ctx)
				if err != nil {
					t.Fatal(err)
				}
				if has := got.Context != nil; has != tt.wantContext {
					t.Errorf("context returned: %v, want %v", has, tt.wantContext)
				}
				want, gotRest := *stored, *got
				want.Context, gotRest.Context = nil, nil
				if !reflect.DeepEqual(gotRest, want) {
					t.Errorf("returned %+v, want the store's command %+v", gotRest, want)
				}
				if stored.Context == nil {
					t.Error("the store's command lost its context")
				}
			})
		}
	}
}
