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
// is caught before a deploy. It works because config.LoadYAMLStrict runs the full startup Init;
// this pins that, should config loading ever change.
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
