package plugin

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// fixed is an identity plugin that names every caller with its configured user.
type fixed struct {
	User string `yaml:"user"`
}

func (f *fixed) Identify(*http.Request) (Caller, error) { return Caller{User: f.User}, nil }

var fixedPlugin = IdentityPlugin(`fixed`, func() *fixed { return &fixed{} })

// An `identity:` section decodes into Identity, and after Build the section is the plugin itself.
func TestIdentityBuildsFromYAML(t *testing.T) {

	var cfg struct {
		Identity *Identity `yaml:"identity"`
	}
	if err := yaml.Unmarshal([]byte("identity:\n  plugin: fixed\n  context:\n    user: alice\n"), &cfg); err != nil {
		t.Fatal(err)
	}

	if err := cfg.Identity.Build(newRegistry(t, fixedPlugin)); err != nil {
		t.Fatal(err)
	}

	got, err := cfg.Identity.Identify(httptest.NewRequest(`GET`, `/`, nil))
	if err != nil || got.User != `alice` {
		t.Errorf("Identify = %+v, %v; want alice, nil", got, err)
	}

}

// Resolve and Build reject a section that doesn't name an identity plugin.
func TestIdentityRejects(t *testing.T) {

	r := newRegistry(t, fixedPlugin, echoPlugin)
	tests := []struct {
		name    string
		plugin  string
		context map[string]any
		wantErr string
	}{
		{`no plugin`, ``, nil, ErrPluginRequired.Error()},
		{`unknown plugin`, `nope`, nil, `unknown identity plugin "nope"; available: fixed`},
		{`plugin of another kind`, `command.echo`, nil, `plugin command.echo has kind command, want identity`},
		{`unknown setting`, `fixed`, map[string]any{`nope`: 1}, `field nope not found`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id := &Identity{Config: Config{Plugin: tt.plugin, Context: ctxOf(tt.context)}}
			for stage, err := range map[string]error{`Resolve`: id.Resolve(r), `Build`: id.Build(r)} {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("%s: got %v, want an error containing %q", stage, err, tt.wantErr)
				}
			}
			if id.Identifier != nil {
				t.Error("a failed Build left a plugin in the section")
			}
		})
	}

	if err := (&Identity{}).Resolve(r); !errors.Is(err, ErrPluginRequired) {
		t.Errorf("got %v, want ErrPluginRequired", err)
	}

}

// Printing a built section shows only its config, never the plugin instance.
func TestIdentityPrintsConfigOnly(t *testing.T) {

	id := &Identity{Config: Config{Plugin: `fixed`, Context: ctxOf(map[string]any{`user`: `alice`})}}
	if err := id.Build(newRegistry(t, fixedPlugin)); err != nil {
		t.Fatal(err)
	}

	asJSON, err := json.Marshal(id)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"plugin":"fixed","context":{"user":"alice"}}`; string(asJSON) != want {
		t.Errorf("JSON = %s, want %s", asJSON, want)
	}

	asYAML, err := yaml.Marshal(id)
	if err != nil {
		t.Fatal(err)
	}
	if want := "plugin: fixed\ncontext:\n    user: alice\n"; string(asYAML) != want {
		t.Errorf("YAML = %q, want %q", asYAML, want)
	}

}
