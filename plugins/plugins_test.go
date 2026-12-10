package plugins

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/patterninc/heimdall/pkg/plugin"
)

// Public lists every plugin built for plugin_directory, under the same ID, so a build can
// switch between compiled-in and .so plugins without changing its config. plugins/<kind>/<name>/
// is the plugin <kind>.<name>.
func TestPublicMatchesPluginDirectories(t *testing.T) {

	dirs, err := filepath.Glob(filepath.Join(`*`, `*`, `*.go`))
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, file := range dirs {
		kind, name := filepath.Split(filepath.Dir(file))
		if kind = filepath.Clean(kind); !slices.Contains(want, kind+`.`+name) {
			want = append(want, kind+`.`+name)
		}
	}
	slices.Sort(want)

	var got []string
	for _, p := range Public() {
		got = append(got, p.ID())
	}
	slices.Sort(got)

	if !slices.Equal(got, want) {
		t.Errorf("Public() = %v, want %v", got, want)
	}

	r, err := plugin.NewRegistry(Public()...)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.NewCommand(`ping`, nil); err != nil {
		t.Errorf("build ping: %v", err)
	}
	if _, err := r.Resolve(plugin.KindIdentity, `header`); err != nil {
		t.Errorf("resolve header: %v", err)
	}

}

// PostgresStore is the store that ships with heimdall. It's kept out of Public, so a build that
// compiles in Public and a store of its own has exactly one store.
func TestPostgresStore(t *testing.T) {
	if got := PostgresStore.ID(); got != `store.postgres` {
		t.Errorf("PostgresStore.ID() = %q, want store.postgres", got)
	}
	for _, p := range Public() {
		if p.Kind() == plugin.KindStore {
			t.Errorf("Public() includes the store %s", p.ID())
		}
	}
}

// The api plugins ship compiled in, not as .so files: API lists them, Public doesn't.
func TestAPI(t *testing.T) {
	var got []string
	for _, p := range API() {
		if p.Kind() != plugin.KindAPI {
			t.Errorf("API() includes %s, which isn't an api plugin", p.ID())
		}
		got = append(got, p.ID())
	}
	if want := []string{`api.health`, `api.proxy`}; !slices.Equal(got, want) {
		t.Errorf("API() = %v, want %v", got, want)
	}
	for _, p := range Public() {
		if p.Kind() == plugin.KindAPI {
			t.Errorf("Public() includes the api plugin %s", p.ID())
		}
	}
}
