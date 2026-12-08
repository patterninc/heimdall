package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// allowList is an rbac plugin that lets its listed users run any query.
type allowList struct {
	Users []string `yaml:"users"`
	inits int
}

func (a *allowList) Init() error {
	a.inits++
	if len(a.Users) == 0 {
		return errors.New(`users is required`)
	}
	return nil
}

func (a *allowList) HasAccess(_ context.Context, user, _ string) (bool, error) {
	for _, u := range a.Users {
		if u == user {
			return true, nil
		}
	}
	return false, nil
}

var allowListPlugin = RBACPlugin(`allowlist`, func() *allowList { return &allowList{} })

// An `rbacs:` entry decodes into RBAC, and after Build the entry is the plugin itself.
func TestRBACBuildsFromYAML(t *testing.T) {

	var cfg struct {
		RBACs []*RBAC `yaml:"rbacs"`
	}
	src := "rbacs:\n  - name: lake\n    plugin: allowlist\n    context:\n      users: [alice]\n"
	if err := yaml.Unmarshal([]byte(src), &cfg); err != nil {
		t.Fatal(err)
	}

	r := cfg.RBACs[0]
	if err := r.Build(newRegistry(t, allowListPlugin)); err != nil {
		t.Fatal(err)
	}

	if r.Name != `lake` {
		t.Errorf("Name = %q, want lake", r.Name)
	}
	for user, want := range map[string]bool{`alice`: true, `bob`: false} {
		got, err := r.HasAccess(t.Context(), user, `select 1`)
		if err != nil || got != want {
			t.Errorf("HasAccess(%s) = %v, %v; want %v, nil", user, got, err, want)
		}
	}

}

// Resolve checks the entry without running the plugin's Init; Build runs it.
func TestRBACResolveDoesNotInit(t *testing.T) {

	reg := newRegistry(t, allowListPlugin)
	r := &RBAC{Name: `lake`, Config: Config{Plugin: `rbac.allowlist`}}

	if err := r.Resolve(reg); err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if r.AccessChecker != nil {
		t.Fatal("Resolve built the plugin")
	}

	// no users: Init fails, so only Build sees it
	if err := r.Build(reg); err == nil || !strings.Contains(err.Error(), `plugin rbac.allowlist: users is required`) {
		t.Errorf("Build: got %v, want the plugin's Init error", err)
	}

}

// Resolve and Build reject an entry that has no name or doesn't name an rbac plugin.
func TestRBACRejects(t *testing.T) {

	reg := newRegistry(t, allowListPlugin, echoPlugin)
	tests := []struct {
		name    string
		rbac    string
		plugin  string
		context map[string]any
		wantErr string
	}{
		{`no name`, ``, `allowlist`, map[string]any{`users`: []any{`alice`}}, ErrRBACNameRequired.Error()},
		{`no plugin`, `lake`, ``, nil, ErrPluginRequired.Error()},
		{`unknown plugin`, `lake`, `nope`, nil, `unknown rbac plugin "nope"; available: allowlist`},
		{`plugin of another kind`, `lake`, `command.echo`, nil, `plugin command.echo has kind command, want rbac`},
		{`unknown setting`, `lake`, `allowlist`, map[string]any{`nope`: 1}, `field nope not found`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &RBAC{Name: tt.rbac, Config: Config{Plugin: tt.plugin, Context: ctxOf(tt.context)}}
			for stage, err := range map[string]error{`Resolve`: r.Resolve(reg), `Build`: r.Build(reg)} {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("%s: got %v, want an error containing %q", stage, err, tt.wantErr)
				}
			}
			if r.AccessChecker != nil {
				t.Error("a failed Build left a plugin in the entry")
			}
		})
	}

}

// Printing a built entry shows only its config, never the plugin instance.
func TestRBACPrintsConfigOnly(t *testing.T) {

	r := &RBAC{Name: `lake`, Config: Config{Plugin: `allowlist`, Context: ctxOf(map[string]any{`users`: []any{`alice`}})}}
	if err := r.Build(newRegistry(t, allowListPlugin)); err != nil {
		t.Fatal(err)
	}

	asJSON, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"name":"lake","plugin":"allowlist","context":{"users":["alice"]}}`; string(asJSON) != want {
		t.Errorf("JSON = %s, want %s", asJSON, want)
	}

	asYAML, err := yaml.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if want := "name: lake\nplugin: allowlist\ncontext:\n    users:\n        - alice\n"; string(asYAML) != want {
		t.Errorf("YAML = %q, want %q", asYAML, want)
	}

}
