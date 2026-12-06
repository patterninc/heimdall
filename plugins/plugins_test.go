package plugins

import (
	"os"
	"slices"
	"testing"

	"github.com/patterninc/heimdall/pkg/plugin"
)

// Public lists every plugin built for plugin_directory, under the same name, so a build can
// switch between compiled-in and .so plugins without changing its config.
func TestPublicMatchesPluginDirectories(t *testing.T) {

	entries, err := os.ReadDir(`.`)
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, e := range entries {
		// auth_header is an auth plugin, configured by path until the identity kind lands
		if e.IsDir() && e.Name() != `auth_header` {
			want = append(want, `command.`+e.Name())
		}
	}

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

}
