package cluster

import (
	"bytes"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// decodeRBACs decodes a cluster's `rbac:` list the way heimdall loads config: unknown keys fail.
func decodeRBACs(t *testing.T, src string) ([]*RBAC, error) {
	t.Helper()
	var c struct {
		RBACs []*RBAC `yaml:"rbac"`
	}
	dec := yaml.NewDecoder(bytes.NewReader([]byte(src)))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		return nil, err
	}
	if err := initRBACs(c.RBACs); err != nil {
		return nil, err
	}
	return c.RBACs, nil
}

// Each entry names an rbac; on_deny is optional and defaults to warn.
func TestRBACDecodes(t *testing.T) {

	got, err := decodeRBACs(t, `
rbac:
  - name: lake
  - name: pond
    on_deny: block
  - name: sea
    on_deny: warn
  - name: bay
`)
	if err != nil {
		t.Fatal(err)
	}

	want := []RBAC{
		{Name: `lake`, OnDeny: OnDenyWarn},
		{Name: `pond`, OnDeny: OnDenyBlock},
		{Name: `sea`, OnDeny: OnDenyWarn},
		{Name: `bay`, OnDeny: OnDenyWarn},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d rbacs, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i].Name != want[i].Name || got[i].OnDeny != want[i].OnDeny {
			t.Errorf("rbac[%d] = %s/%s, want %s/%s", i, got[i].Name, got[i].OnDeny, want[i].Name, want[i].OnDeny)
		}
	}

}

// A misspelled key, an unknown on_deny or a missing name fails at startup, not at the first query.
func TestRBACRejects(t *testing.T) {
	tests := []struct {
		name    string
		src     string
		wantErr string
	}{
		{`unknown on_deny`, "rbac:\n  - name: lake\n    on_deny: block-ish\n", `rbac lake: on_deny "block-ish": want warn or block`},
		{`misspelled key`, "rbac:\n  - name: lake\n    on_denied: block\n", `field on_denied not found`},
		{`no name`, "rbac:\n  - on_deny: block\n", ErrRBACNameRequired.Error()},
		{`empty name`, "rbac:\n  - name: ''\n", ErrRBACNameRequired.Error()},
		{`bare name, no name: key`, "rbac:\n  - lake\n", "cannot unmarshal !!str `lake`"},
		{`empty entry`, "rbac:\n  - name: lake\n  -\n", `rbac[1]: ` + ErrRBACEntryEmpty.Error()},
		{`null entry`, "rbac:\n  - null\n", `rbac[0]: ` + ErrRBACEntryEmpty.Error()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := decodeRBACs(t, tt.src)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("got %v, want an error containing %q", err, tt.wantErr)
			}
		})
	}
}

// Printing a cluster shows each rbac's name and on_deny, never the built checker.
func TestRBACPrints(t *testing.T) {
	r := &RBAC{Name: `lake`, OnDeny: OnDenyBlock, AccessChecker: nil}
	out, err := yaml.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if want := "name: lake\non_deny: block\n"; string(out) != want {
		t.Errorf("YAML = %q, want %q", out, want)
	}
}
