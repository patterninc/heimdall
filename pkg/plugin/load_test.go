package plugin

import (
	"errors"
	goplugin "plugin"
	"strings"
	"testing"

	heimdallContext "github.com/patterninc/heimdall/pkg/context"
)

// fakeSO stands in for an opened .so: its exported symbols by name.
type fakeSO map[string]goplugin.Symbol

func (f fakeSO) Lookup(name string) (goplugin.Symbol, error) {
	if s, found := f[name]; found {
		return s, nil
	}
	return nil, errors.New(`symbol ` + name + ` not found`)
}

// A .so registers its plugins through Plugins and nothing else: the original New constructor no
// longer loads, and says what to export instead.
func TestAddFrom(t *testing.T) {

	plugins := []Plugin{echoPlugin}
	legacyNew := func(*heimdallContext.Context) (Handler, error) { return nil, nil }

	tests := []struct {
		name    string
		so      fakeSO
		wantErr string // `` for success
	}{
		{`Plugins`, fakeSO{`Plugins`: &plugins}, ``},
		{`only New`, fakeSO{`New`: legacyNew}, "exports no Plugins: a .so registers its plugins with `var Plugins = []plugin.Plugin{...}`"},
		{`Plugins of the wrong type`, fakeSO{`Plugins`: &legacyNew}, `want []plugin.Plugin`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newRegistry(t)
			err := r.addFrom(tt.so, `echo.so`)
			switch {
			case tt.wantErr == `` && err != nil:
				t.Fatal(err)
			case tt.wantErr == ``:
				if _, err := r.Resolve(KindCommand, `echo`); err != nil {
					t.Errorf("echo isn't registered: %v", err)
				}
			case err == nil || !strings.Contains(err.Error(), tt.wantErr):
				t.Errorf("got %v, want an error containing %q", err, tt.wantErr)
			}
		})
	}

}
