package storetest

import (
	"context"
	"errors"
	"reflect"
	"testing"

	heimdallContext "github.com/patterninc/heimdall/pkg/context"
	"github.com/patterninc/heimdall/pkg/object"
	"github.com/patterninc/heimdall/pkg/object/command"
	"github.com/patterninc/heimdall/pkg/object/status"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// The command and cluster store tests mirror each other (same tests, same cases): the two stores
// must behave the same, apart from the fields only commands have (plugin, is_sync, cluster tags).

// commandView is what the store keeps for a command, in a form reflect.DeepEqual can compare.
type commandView struct {
	ID, Name, Version, User, Description string
	Status                               status.Status
	Plugin                               string
	IsSync                               bool
	Tags, ClusterTags                    []string
	Context                              map[string]any
}

func viewCommand(c *command.Command) commandView {
	v := commandView{
		ID: c.ID, Name: c.Name, Version: c.Version, User: c.User, Description: c.Description,
		Status: c.Status, Plugin: c.Plugin, IsSync: c.IsSync,
		Tags: sorted(c.Tags), ClusterTags: sorted(c.ClusterTags),
	}
	if c.Context != nil {
		v.Context = map[string]any(*c.Context)
	}
	return v
}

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

// mustUpsertCommand stores c and returns it as read back.
func mustUpsertCommand(t *testing.T, s plugin.CommandStore, c *command.Command) *command.Command {
	t.Helper()
	ctx := context.Background()
	if err := s.Upsert(ctx, c); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// TestCommandUpsert inserts a command, then upserts it with every field changed: the row is
// updated in place, and tags and cluster tags are replaced, not appended.
func (st *suite) testCommandUpsert(t *testing.T) {
	s := st.store(t).Commands()
	id := uniqueID(`cmd`)

	first := newCommand(id, status.Active, `alice`, `shell`)
	got := mustUpsertCommand(t, s, first)
	if !reflect.DeepEqual(viewCommand(got), viewCommand(first)) {
		t.Fatalf("insert: got %+v, want %+v", viewCommand(got), viewCommand(first))
	}

	second := &command.Command{
		Object: object.Object{
			ID: id, Name: id + `-2`, Version: `2`, User: `bob`, Description: `second`,
			Tags:    tags(`c`),
			Context: &heimdallContext.Context{`k2`: `v2`},
		},
		Status:      status.Inactive,
		Plugin:      `ping`,
		IsSync:      true,
		ClusterTags: tags(`y`),
	}
	updated := mustUpsertCommand(t, s, second)
	if !reflect.DeepEqual(viewCommand(updated), viewCommand(second)) {
		t.Errorf("upsert: got %+v, want %+v", viewCommand(updated), viewCommand(second))
	}
	if updated.SystemID != got.SystemID || updated.CreatedAt != got.CreatedAt {
		t.Errorf("upsert: system id %d, created_at %d; want them kept: %d, %d",
			updated.SystemID, updated.CreatedAt, got.SystemID, got.CreatedAt)
	}
}

// TestCommandContextKeepsSecrets checks that sensitive context values are stored and read back
// as is: only API responses and `heimdall print` redact them, and plugins need the real values.
func (st *suite) testCommandContextKeepsSecrets(t *testing.T) {
	s := st.store(t).Commands()

	c := newCommand(uniqueID(`cmd`), status.Active, `alice`, `shell`)
	c.Context = &heimdallContext.Context{
		`password`: `s3cret`,
		`nested`:   map[string]any{`token`: `t0k`},
	}
	got := mustUpsertCommand(t, s, c)

	if !reflect.DeepEqual(viewCommand(got).Context, viewCommand(c).Context) {
		t.Errorf("context: got %v, want %v", viewCommand(got).Context, viewCommand(c).Context)
	}
}

// TestCommandSetStatus changes a command's status and records who changed it.
func (st *suite) testCommandSetStatus(t *testing.T) {
	s := st.store(t).Commands()
	id := uniqueID(`cmd`)
	mustUpsertCommand(t, s, newCommand(id, status.Active, `alice`, `shell`))

	ctx := context.Background()
	if err := s.SetStatus(ctx, id, status.Inactive, `bob`); err != nil {
		t.Fatal(err)
	}

	statusOnly, err := s.GetStatus(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if statusOnly.Status != status.Inactive || statusOnly.UpdatedAt == 0 {
		t.Errorf("status %v, updated_at %d; want %v and a time", statusOnly.Status, statusOnly.UpdatedAt, status.Inactive)
	}

	got, err := s.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != status.Inactive || got.User != `bob` {
		t.Errorf("after update: status %v, user %s; want %v, bob", got.Status, got.User, status.Inactive)
	}
}

func (st *suite) testCommandUnknownID(t *testing.T) {
	s := st.store(t).Commands()
	ctx := context.Background()
	id := uniqueID(`missing`)

	tests := []struct {
		name string
		call func() error
	}{
		{`get`, func() error { _, err := s.Get(ctx, id); return err }},
		{`get status`, func() error { _, err := s.GetStatus(ctx, id); return err }},
		{`set status`, func() error { return s.SetStatus(ctx, id, status.Inactive, `bob`) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.call(); !errors.Is(err, plugin.ErrNotFound) {
				t.Errorf("got error %v, want %v", err, plugin.ErrNotFound)
			}
		})
	}
}

// TestCommandList lists three commands under a prefix no other test uses. Results are newest
// first and carry their tags.
func (st *suite) testCommandList(t *testing.T) {
	s := st.store(t).Commands()
	prefix := uniqueID(`ls`)

	created := map[string]*command.Command{}
	for _, c := range []*command.Command{
		newCommand(prefix+`-a`, status.Active, `alice`, `shell`),
		newCommand(prefix+`-b`, status.Inactive, `bob`, `ping`),
		newCommand(prefix+`-c`, status.Deleted, `alice`, `shell`),
	} {
		created[c.ID] = mustUpsertCommand(t, s, c)
	}

	tests := []struct {
		name  string
		query plugin.CatalogQuery
		want  []string // ids, newest first
	}{
		{`name only`, plugin.CatalogQuery{}, []string{`c`, `b`, `a`}},
		{`id`, plugin.CatalogQuery{ID: prefix + `-b`}, []string{`b`}},
		{`version`, plugin.CatalogQuery{Version: `2`}, nil},
		{`statuses`, plugin.CatalogQuery{Statuses: []status.Status{status.Active, status.Inactive}}, []string{`b`, `a`}},
		{`user`, plugin.CatalogQuery{User: `bob`}, []string{`b`}},
		{`plugin`, plugin.CatalogQuery{Plugin: `shell`}, []string{`c`, `a`}},
		{`all filters`, plugin.CatalogQuery{User: `alice`, Plugin: `shell`, Statuses: []status.Status{status.Deleted}}, []string{`c`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.query.Name = prefix + `-%`
			got, err := s.List(context.Background(), tt.query)
			if err != nil {
				t.Fatal(err)
			}

			var ids []string
			for _, c := range got {
				ids = append(ids, c.ID[len(prefix)+1:])
				if want := created[c.ID]; want == nil {
					t.Errorf("listed %s, which this test did not create", c.ID)
				} else if !reflect.DeepEqual(viewCommand(c), viewCommand(want)) {
					t.Errorf("listed %+v, want %+v", viewCommand(c), viewCommand(want))
				}
			}
			if !reflect.DeepEqual(ids, tt.want) {
				t.Errorf("got %v, want %v", ids, tt.want)
			}
		})
	}
}
