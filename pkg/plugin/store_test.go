package plugin

import (
	"strings"
	"testing"

	"github.com/patterninc/heimdall/pkg/context"
)

// memo is a store plugin with one setting. Its stores embed the interfaces to satisfy them: the
// tests only build it and hand its stores out, so no store method is called.
type memo struct {
	DSN    string `yaml:"dsn"`
	inited bool

	commands memoCommands
	clusters memoClusters
	jobs     memoJobs
}

type (
	memoCommands struct{ CommandStore }
	memoClusters struct{ ClusterStore }
	memoJobs     struct{ JobStore }
)

func (m *memo) Commands() CommandStore { return &m.commands }
func (m *memo) Clusters() ClusterStore { return &m.clusters }
func (m *memo) Jobs() JobStore         { return &m.jobs }

func (m *memo) Init() error {
	m.inited = true
	return nil
}

var memoPlugin = StorePlugin(`memo`, func() *memo { return &memo{DSN: `default`} })

// A store plugin registers under the store kind and builds like the other kinds: its settings are
// decoded strictly, over the defaults its constructor set, and its Init runs.
func TestStorePluginBuilds(t *testing.T) {

	if got := memoPlugin.ID(); got != `store.memo` {
		t.Errorf("ID = %q, want store.memo", got)
	}

	r := newRegistry(t, memoPlugin, echoPlugin)
	tests := []struct {
		name     string
		ref      string
		settings map[string]any
		wantDSN  string
		wantErr  string
	}{
		{`defaults`, `memo`, nil, `default`, ``},
		{`settings`, `memo`, map[string]any{`dsn`: `postgres://db`}, `postgres://db`, ``},
		{`full ID`, `store.memo`, nil, `default`, ``},
		{`unknown setting`, `memo`, map[string]any{`nope`: 1}, ``, `field nope not found`},
		{`unknown store`, `nope`, nil, ``, `unknown store plugin "nope"; available: memo`},
		{`plugin of another kind`, `command.echo`, nil, ``, `plugin command.echo has kind command, want store`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var ctx *context.Context
			if tt.settings != nil {
				c := context.Context(tt.settings)
				ctx = &c
			}

			s, err := build[Storer](r, KindStore, Config{Plugin: tt.ref, Context: ctx})
			if tt.wantErr != `` {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("got %v, want an error containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}

			m := s.(*memo)
			if m.DSN != tt.wantDSN || !m.inited {
				t.Errorf("got dsn %q, inited %v; want %q, true", m.DSN, m.inited, tt.wantDSN)
			}
		})
	}

}

// Store is the plugin's stores, one field per kind of object: h.store.Jobs.Insert(ctx, j).
func TestStoreUsesThePluginsStores(t *testing.T) {

	m := &memo{}
	var s Store
	s.use(m)

	if s.Commands != CommandStore(&m.commands) || s.Clusters != ClusterStore(&m.clusters) || s.Jobs != JobStore(&m.jobs) {
		t.Errorf("Store = %+v; want the plugin's own stores", s)
	}

}
