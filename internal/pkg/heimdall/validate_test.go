package heimdall

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/patterninc/heimdall/pkg/object"
)

// runValidate writes config to a temp file, with plugin_directory set to an empty directory, and
// runs `heimdall validate` on it.
func runValidate(t *testing.T, config string) error {
	t.Helper()
	dir := t.TempDir()
	plugins := filepath.Join(dir, `plugins`)
	if err := os.Mkdir(plugins, 0o700); err != nil {
		t.Fatal(err)
	}
	conf := filepath.Join(dir, `heimdall.yaml`)
	if err := os.WriteFile(conf, []byte(`plugin_directory: `+plugins+"\n"+config), 0o600); err != nil {
		t.Fatal(err)
	}
	var runErr error
	captureStdout(t, func() {
		runErr = New().Run([]string{`heimdall`, `validate`, `-conf`, conf})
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
	if err == nil || !strings.Contains(err.Error(), `command ping-0.0.1: unknown plugin: no-such-plugin`) {
		t.Errorf("got error %v, want it to name the command and the missing plugin", err)
	}
}

// validate doesn't build anything: no plugin constructors, no RBAC Init. Ranger's Init syncs over
// the network, so an unreachable Ranger must not fail validation.
func TestValidateDoesNotInitRBAC(t *testing.T) {
	err := runValidate(t, `
rbacs:
  - type: apache_ranger
    name: ranger
    service_name: trino
    client:
      endpoint: http://127.0.0.1:1
    parser:
      type: trino
      default_catalog: hive
`)
	if err != nil {
		t.Errorf("validate: %v", err)
	}
}
