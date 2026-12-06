package heimdall

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/babourine/x/pkg/set"

	"github.com/patterninc/heimdall/internal/pkg/database"
	heimdallContext "github.com/patterninc/heimdall/pkg/context"
	"github.com/patterninc/heimdall/pkg/object"
	"github.com/patterninc/heimdall/pkg/object/command"
	"github.com/patterninc/heimdall/pkg/object/status"
)

// The command and cluster DAL tests mirror each other (same tests, same cases): the two DALs
// must behave the same, apart from the fields only commands have (plugin, is_sync, cluster tags).

// commandView is what the DAL stores for a command, in a form reflect.DeepEqual can compare.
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

func mustSubmitCommand(t *testing.T, h *Heimdall, c *command.Command) *command.Command {
	t.Helper()
	got, err := h.submitCommand(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	return got.(*command.Command)
}

// TestCommandUpsert inserts a command, then upserts it with every field changed: the row is
// updated in place, and tags and cluster tags are replaced, not appended.
func TestCommandUpsert(t *testing.T) {
	h := newDAL(t)
	id := uniqueID(`cmd`)

	first := newCommand(id, status.Active, `alice`, `shell`)
	got := mustSubmitCommand(t, h, first)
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
		ClusterTags: tags(`y`), // non-empty: see TestWantCommandUpsertClearsTags
	}
	updated := mustSubmitCommand(t, h, second)
	if !reflect.DeepEqual(viewCommand(updated), viewCommand(second)) {
		t.Errorf("upsert: got %+v, want %+v", viewCommand(updated), viewCommand(second))
	}
	if updated.SystemID != got.SystemID || updated.CreatedAt != got.CreatedAt {
		t.Errorf("upsert: system id %d, created_at %d; want them kept: %d, %d",
			updated.SystemID, updated.CreatedAt, got.SystemID, got.CreatedAt)
	}
}

// WHAT: upserting a command with no tags or cluster tags (an empty list, or the field left out)
// stores none. In commandUpsert (and clusterUpsert, and the job insert), guard on the set, not on
// PrepareSliceQuery's args, which always hold the id:
//
//	if c.Tags != nil && c.Tags.Len() > 0 { /* insert tags */ }
//
// WHY: `len(tagItems) > 0` is always true, so an empty set renders `values ;` and fails with a
// SQL syntax error, and a nil set panics in SliceAny. PUT /command/{id} never calls Init (which
// adds the _id/_name/_version tags for config-loaded commands), so `"cluster_tags": []` returns
// a 500, and leaving the field out drops the connection.
func TestWantCommandUpsertClearsTags(t *testing.T) {
	t.Skip("want: a command upsert with empty or missing tags stores none")
	h := newDAL(t)

	tests := []struct {
		name string
		tags func() *set.Set[string]
	}{
		{`empty`, func() *set.Set[string] { return tags() }},
		{`missing`, func() *set.Set[string] { return nil }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newCommand(uniqueID(`cmd`), status.Active, `alice`, `shell`)
			mustSubmitCommand(t, h, c)

			c.Tags, c.ClusterTags = tt.tags(), tt.tags()
			got := mustSubmitCommand(t, h, c)
			if got.Tags.Len() != 0 || got.ClusterTags.Len() != 0 {
				t.Errorf("tags %v, cluster tags %v; want none", sorted(got.Tags), sorted(got.ClusterTags))
			}
		})
	}
}

// TestCommandContextKeepsSecrets checks that sensitive context values are stored and read back
// as is: only API responses and `heimdall print` redact them, and plugins need the real values.
func TestCommandContextKeepsSecrets(t *testing.T) {
	h := newDAL(t)

	c := newCommand(uniqueID(`cmd`), status.Active, `alice`, `shell`)
	c.Context = &heimdallContext.Context{
		`password`: `s3cret`,
		`nested`:   map[string]any{`token`: `t0k`},
	}
	got := mustSubmitCommand(t, h, c)

	if !reflect.DeepEqual(viewCommand(got).Context, viewCommand(c).Context) {
		t.Errorf("context: got %v, want %v", viewCommand(got).Context, viewCommand(c).Context)
	}
}

// TestCommandStatusUpdate changes a command's status and records who changed it.
func TestCommandStatusUpdate(t *testing.T) {
	h := newDAL(t)
	id := uniqueID(`cmd`)
	mustSubmitCommand(t, h, newCommand(id, status.Active, `alice`, `shell`))

	ctx := context.Background()
	res, err := h.updateCommandStatus(ctx, &command.Command{Object: object.Object{ID: id, User: `bob`}, Status: status.Inactive})
	if err != nil {
		t.Fatal(err)
	}
	if s := res.(*command.Command).Status; s != status.Inactive {
		t.Errorf("update returned status %v, want %v", s, status.Inactive)
	}

	got, err := h.getCommand(ctx, &command.Command{Object: object.Object{ID: id}})
	if err != nil {
		t.Fatal(err)
	}
	if c := got.(*command.Command); c.Status != status.Inactive || c.User != `bob` {
		t.Errorf("after update: status %v, user %s; want %v, bob", c.Status, c.User, status.Inactive)
	}
}

func TestCommandUnknownID(t *testing.T) {
	h := newDAL(t)
	ctx := context.Background()
	unknown := &command.Command{Object: object.Object{ID: uniqueID(`missing`), User: `bob`}, Status: status.Inactive}

	tests := []struct {
		name string
		call func() (any, error)
	}{
		{`get`, func() (any, error) { return h.getCommand(ctx, unknown) }},
		{`get status`, func() (any, error) { return h.getCommandStatus(ctx, unknown) }},
		{`update status`, func() (any, error) { return h.updateCommandStatus(ctx, unknown) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := tt.call(); !errors.Is(err, ErrUnknownCommandID) {
				t.Errorf("got error %v, want %v", err, ErrUnknownCommandID)
			}
		})
	}
}

// TestCommandListFilters lists three commands under a prefix no other test uses. Results are newest
// first and carry their tags.
func TestCommandListFilters(t *testing.T) {
	h := newDAL(t)
	prefix := uniqueID(`ls`)

	created := map[string]*command.Command{}
	for _, c := range []*command.Command{
		newCommand(prefix+`-a`, status.Active, `alice`, `shell`),
		newCommand(prefix+`-b`, status.Inactive, `bob`, `ping`),
		newCommand(prefix+`-c`, status.Deleted, `alice`, `shell`),
	} {
		created[c.ID] = mustSubmitCommand(t, h, c)
	}

	tests := []struct {
		name   string
		filter database.Filter
		want   []string // ids, newest first
	}{
		{`name only`, database.Filter{}, []string{`c`, `b`, `a`}},
		{`status list`, database.Filter{`status`: `ACTIVE,INACTIVE`}, []string{`b`, `a`}},
		{`username`, database.Filter{`username`: `bob`}, []string{`b`}},
		{`plugin`, database.Filter{`plugin`: `shell`}, []string{`c`, `a`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.filter[`name`] = prefix + `-%`
			res, err := h.getCommands(context.Background(), &tt.filter)
			if err != nil {
				t.Fatal(err)
			}

			var ids []string
			for _, c := range res.(*resultset).Data.([]*command.Command) {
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

func TestCommandStatuses(t *testing.T) {
	h := newDAL(t)

	res, err := h.getCommandStatuses(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}

	want := []any{`ACTIVE`, `DELETED`, `INACTIVE`}
	if !reflect.DeepEqual(res, want) {
		t.Errorf("got %v, want %v", res, want)
	}
}
