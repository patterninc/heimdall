package heimdall

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/patterninc/heimdall/internal/pkg/identity/header"
	"github.com/patterninc/heimdall/internal/pkg/object/command/ping"
	"github.com/patterninc/heimdall/internal/pkg/rbac/ranger"
	"github.com/patterninc/heimdall/internal/pkg/store/postgres"
	"github.com/patterninc/heimdall/pkg/object"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// runValidate writes config to a temp file, with plugin_directory set to an empty directory, and
// runs `heimdall validate` on it.
func runValidate(t *testing.T, config string) error {
	t.Helper()
	plugins := filepath.Join(t.TempDir(), `plugins`)
	if err := os.Mkdir(plugins, 0o700); err != nil {
		t.Fatal(err)
	}
	return runValidateWith(t, `plugin_directory: `+plugins+"\n"+config)
}

// testStore is a store section validate accepts: validate never connects to it.
const testStore = "store:\n  connection_string: postgres://heimdall@127.0.0.1:5433/heimdall\n"

// runValidateWith runs `heimdall validate` on config, with the given compiled-in plugins. A config
// without a store section gets testStore.
func runValidateWith(t *testing.T, config string, plugins ...plugin.Plugin) error {
	t.Helper()
	if !strings.HasPrefix(config, `store:`) && !strings.Contains(config, "\nstore:") {
		config += "\n" + testStore
	}
	return runValidateAsWritten(t, config, plugins...)
}

// runValidateAsWritten runs `heimdall validate` on config exactly as written, with the given
// compiled-in plugins. Without a store plugin among them it compiles in store.postgres, as the
// distributed binary does.
func runValidateAsWritten(t *testing.T, config string, plugins ...plugin.Plugin) error {
	t.Helper()
	if !slices.ContainsFunc(plugins, func(p plugin.Plugin) bool { return p.Kind() == plugin.KindStore }) {
		plugins = append(slices.Clone(plugins), postgres.Plugin)
	}
	conf := filepath.Join(t.TempDir(), `heimdall.yaml`)
	if err := os.WriteFile(conf, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	var runErr error
	captureStdout(t, func() {
		runErr = New(plugins...).Run([]string{`heimdall`, `validate`, `-conf`, conf})
	})
	return runErr
}

// `heimdall validate` rejects a catalog without routing tags, naming the object, so a bad config
// is caught before a deploy. validate runs the same catalog checks as server startup.
func TestValidateRejectsUntaggedCatalog(t *testing.T) {
	tests := []struct {
		name   string
		config string
		object string // the object the error must name
	}{
		{`command without tags`, `
commands:
  - name: ping-0.0.1
    version: 0.0.1
    plugin: ping
    cluster_tags: [type:localhost]
`, `command ping-0.0.1`},
		{`command without cluster_tags`, `
commands:
  - name: ping-0.0.1
    version: 0.0.1
    plugin: ping
    tags: [type:ping]
`, `command ping-0.0.1`},
		{`cluster without tags`, `
clusters:
  - name: localhost-0.0.1
    version: 0.0.1
`, `cluster localhost-0.0.1`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := runValidate(t, tt.config)
			if !errors.Is(err, object.ErrRoutingTagsRequired) {
				t.Fatalf("got error %v, want %v", err, object.ErrRoutingTagsRequired)
			}
			if !strings.Contains(err.Error(), tt.object) {
				t.Errorf("error %q doesn't name %s", err, tt.object)
			}
		})
	}

	// no commands, so no plugin is needed
	if err := runValidate(t, "clusters:\n  - name: localhost-0.0.1\n    version: 0.0.1\n    tags: [type:localhost]\n"); err != nil {
		t.Errorf("validate a tagged cluster: %v", err)
	}
}

// validate resolves every plugin the config names, so a typo in a plugin name fails before a
// deploy, naming the command.
func TestValidateResolvesPlugins(t *testing.T) {
	err := runValidate(t, `
commands:
  - name: ping-0.0.1
    version: 0.0.1
    plugin: no-such-plugin
    tags: [type:ping]
    cluster_tags: [type:localhost]
`)
	if err == nil || !strings.Contains(err.Error(), `command ping-0.0.1: unknown command plugin "no-such-plugin"`) {
		t.Errorf("got error %v, want it to name the command and the missing plugin", err)
	}
}

// A build with compiled-in plugins needs no plugin_directory, and the config can name a plugin
// by its bare name or by its full ID.
func TestValidateCompiledInPlugins(t *testing.T) {
	for _, ref := range []string{`ping`, `command.ping`} {
		t.Run(ref, func(t *testing.T) {
			err := runValidateWith(t, `
commands:
  - name: ping-0.0.1
    version: 0.0.1
    plugin: `+ref+`
    tags: [type:ping]
    cluster_tags: [type:localhost]
`, ping.Plugin)
			if err != nil {
				t.Errorf("validate: %v", err)
			}
		})
	}
}

// validate doesn't build anything: no plugin constructors, no rbac Init. Ranger's Init syncs over
// the network, so an unreachable Ranger must not fail validation.
func TestValidateDoesNotInitRBAC(t *testing.T) {
	err := runValidateWith(t, rangerRBAC(`lake`, ``), ranger.Plugin)
	if err != nil {
		t.Errorf("validate: %v", err)
	}
}

// rangerRBAC is an `rbac:` section with one Ranger rbac, which never syncs during validate, and
// extra lines appended to its context.
func rangerRBAC(name, extra string) string {
	return `
rbac:
  - name: ` + name + `
    plugin: ranger
    context:
      service_name: trino
      client:
        endpoint: http://127.0.0.1:1
      parser:
        type: trino
        default_catalog: hive
` + extra
}

// validate checks the rbacs and the clusters that use them, so a misnamed rbac or a misspelled
// setting fails validation rather than the first server start.
func TestValidateRBACs(t *testing.T) {
	// cluster is a cluster section whose rbac: list is the given YAML
	cluster := func(rbac string) string {
		return `
clusters:
  - name: trino-0.0.1
    version: 0.0.1
    tags: [type:trino]
` + rbac
	}
	uses := func(name string) string { return cluster("    rbac:\n      - name: " + name + "\n") }
	tests := []struct {
		name    string
		config  string
		wantErr string
	}{
		{`cluster uses an rbac`, rangerRBAC(`lake`, ``) + uses(`lake`), ``},
		{`cluster blocks on an rbac`, rangerRBAC(`lake`, ``) + cluster("    rbac:\n      - name: lake\n        on_deny: block\n"), ``},
		{`cluster with an unknown on_deny`, rangerRBAC(`lake`, ``) + cluster("    rbac:\n      - name: lake\n        on_deny: maybe\n"), `cluster trino-0.0.1: rbac lake: on_deny "maybe"`},
		{`cluster names an rbac without name:`, rangerRBAC(`lake`, ``) + cluster("    rbac: [lake]\n"), "cannot unmarshal !!str `lake`"},
		{`cluster entry without a name`, rangerRBAC(`lake`, ``) + cluster("    rbac:\n      - on_deny: block\n"), `cluster trino-0.0.1: rbac name is required`},
		{`cluster uses an unknown rbac`, rangerRBAC(`lake`, ``) + uses(`pond`), `cluster trino-0.0.1: unknown rbac "pond"`},
		{`cluster with an empty rbac entry`, rangerRBAC(`lake`, ``) + cluster("    rbac:\n      - name: lake\n      -\n"), `cluster trino-0.0.1: rbac[1]: rbac entry is empty`},
		{`rbac without a name`, rangerRBAC(`""`, ``), `rbac[0]: ` + plugin.ErrRBACNameRequired.Error()},
		{`empty rbac entry`, rangerRBAC(`lake`, "  -\n"), `rbac[1]: rbac entry is empty`},
		{`null rbac entry`, "rbac:\n  - null\n", `rbac[0]: rbac entry is empty`},
		{`two rbacs with one name`, rangerRBAC(`lake`, ``) + strings.Replace(rangerRBAC(`lake`, ``), "rbac:\n", ``, 1), `rbac lake: rbac names are not unique`},
		{`the 1.x rbacs key`, strings.Replace(rangerRBAC(`lake`, ``), "rbac:\n", "rbacs:\n", 1), `field rbacs not found`},
		{`the 1.x rbacs key on a cluster`, rangerRBAC(`lake`, ``) + cluster("    rbacs: [lake]\n"), `field rbacs not found`},
		{`unknown plugin`, strings.Replace(rangerRBAC(`lake`, ``), `plugin: ranger`, `plugin: nope`, 1), `rbac lake: unknown rbac plugin "nope"; available: ranger`},
		{`plugin of another kind`, strings.Replace(rangerRBAC(`lake`, ``), `plugin: ranger`, `plugin: identity.header`, 1), `plugin identity.header has kind identity, want rbac`},
		{`unknown setting`, rangerRBAC(`lake`, "      nope: 1\n"), `field nope not found`},
		{`missing required setting`, strings.Replace(rangerRBAC(`lake`, ``), `default_catalog: hive`, ``, 1), `ranger parser.default_catalog is required`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := runValidateWith(t, tt.config, ranger.Plugin, header.Plugin)
			if tt.wantErr == `` {
				if err != nil {
					t.Errorf("validate: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("validate: got %v, want an error containing %q", err, tt.wantErr)
			}
		})
	}
}

// validate decodes every command's settings, so a misspelled or unknown key fails validation rather
// than the first server start.
func TestValidateCommandSettings(t *testing.T) {
	config := func(context string) string {
		return `
commands:
  - name: ping-0.0.1
    version: 0.0.1
    plugin: ping
    tags: [type:ping]
    cluster_tags: [type:localhost]
` + context
	}
	if err := runValidateWith(t, config(``), ping.Plugin); err != nil {
		t.Errorf("no settings: %v", err)
	}
	err := runValidateWith(t, config("    context:\n      greeting: hi\n"), ping.Plugin)
	if err == nil || !strings.Contains(err.Error(), `command ping-0.0.1: plugin command.ping: context:`) || !strings.Contains(err.Error(), `field greeting not found`) {
		t.Errorf("got %v, want an error naming the command, the plugin and the unknown key", err)
	}
}

// validate resolves the identity plugin by bare name or full ID, and names the section when it
// can't. The old `auth:` section is rejected, so a config can't keep it by accident.
func TestValidateIdentity(t *testing.T) {
	plugins := []plugin.Plugin{header.Plugin, ping.Plugin}
	tests := []struct {
		name    string
		config  string
		wantErr string // `` for success
	}{
		{`bare name`, "identity:\n  plugin: header\n", ``},
		{`full ID`, "identity:\n  plugin: identity.header\n", ``},
		{`unknown plugin`, "identity:\n  plugin: nope\n", `identity: unknown identity plugin "nope"; available: header`},
		{`plugin of another kind`, "identity:\n  plugin: command.ping\n", `identity: plugin command.ping has kind command, want identity`},
		{`no plugin`, "identity:\n  context:\n    user_header: X-Heimdall-User\n", `identity: plugin is required`},
		{`old auth section`, "auth:\n  plugin: ./header.so\n", `field auth not found`},
		{`misspelled setting`, "identity:\n  plugin: header\n  context:\n    haeder: X-Heimdall-User\n", `field haeder not found`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := runValidateWith(t, tt.config, plugins...)
			switch {
			case tt.wantErr == `` && err != nil:
				t.Errorf("validate: %v", err)
			case tt.wantErr != `` && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Errorf("got error %v, want one containing %q", err, tt.wantErr)
			}
		})
	}
}

// fakeStore is a store plugin with a setting store.postgres doesn't have, so a config validates
// only when the build uses it. validate never builds it, so its stores are never called.
type fakeStore struct {
	Name string `yaml:"name"`
	plugin.Storer
}

var fakeStorePlugin = plugin.StorePlugin(`fake`, func() *fakeStore { return &fakeStore{} })

// The build decides which store `store:` configures: store.postgres, unless the build compiles in
// a store plugin of its own. validate checks the section's settings against that store.
func TestValidateStore(t *testing.T) {
	tests := []struct {
		name    string
		config  string
		plugins []plugin.Plugin
		wantErr string // empty: valid
	}{
		{`the distributed binary's store`, testStore, nil, ``},
		{`no store section`, `plugin_directory: ` + t.TempDir() + "\n", nil, `store: is required`},
		{`setting postgres doesn't have`, "store:\n  nope: 1\n", nil, `store: plugin store.postgres: context:`},
		{`the build's own store`, "store:\n  name: x\n", []plugin.Plugin{fakeStorePlugin}, ``},
		{`the build's own store, not postgres`, testStore, []plugin.Plugin{fakeStorePlugin}, `field connection_string not found`},
		{`two store plugins`, "store:\n  name: x\n", []plugin.Plugin{fakeStorePlugin, postgres.Plugin}, `a build registers one store plugin, found 2: fake, postgres`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := runValidateAsWritten(t, tt.config, tt.plugins...)
			if tt.wantErr == `` {
				if err != nil {
					t.Fatalf("validate: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("got %v, want an error containing %q", err, tt.wantErr)
			}
		})
	}
}

// A build without a store plugin fails, naming what's missing: heimdall has no default store.
func TestValidateWithoutStorePlugin(t *testing.T) {
	conf := filepath.Join(t.TempDir(), `heimdall.yaml`)
	if err := os.WriteFile(conf, []byte(testStore), 0o600); err != nil {
		t.Fatal(err)
	}
	var err error
	captureStdout(t, func() {
		err = New(ping.Plugin).Run([]string{`heimdall`, `validate`, `-conf`, conf})
	})
	if want := `store: no store plugin is registered`; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("got %v, want an error containing %q", err, want)
	}
}
