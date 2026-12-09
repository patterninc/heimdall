package heimdall

import (
	"strings"
	"testing"

	"github.com/babourine/x/pkg/set"

	"github.com/patterninc/heimdall/pkg/plugin"
)

// validate accepts users, groups, both or neither, and rejects blank names and unknown keys.
func TestValidateAdmins(t *testing.T) {
	tests := []struct {
		name    string
		config  string
		wantErr string // `` for success
	}{
		{`no section`, ``, ``},
		{`users only`, "admins:\n  users: [alice]\n", ``},
		{`groups only`, "admins:\n  groups: [ops]\n", ``},
		{`users and groups`, "admins:\n  users: [alice, bob]\n  groups: [ops]\n", ``},
		{`empty section`, "admins: {}\n", ``},
		{`blank user`, "admins:\n  users: [alice, '']\n", `admins: users: a name is blank`},
		{`blank group`, "admins:\n  groups: ['']\n", `admins: groups: a name is blank`},
		{`misspelled key`, "admins:\n  user: [alice]\n", `field user not found`},
		{`not a list`, "admins:\n  users: alice\n", `cannot unmarshal`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := runValidateWith(t, tt.config)
			switch {
			case tt.wantErr == `` && err != nil:
				t.Errorf("validate: %v", err)
			case tt.wantErr != `` && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Errorf("got error %v, want one containing %q", err, tt.wantErr)
			}
		})
	}
}

// A caller is an admin by user name or by any of their groups; an anonymous caller never is.
func TestAdminsHas(t *testing.T) {
	admins := &Admins{Users: *set.New([]string{`alice`}), Groups: *set.New([]string{`ops`})}
	groups := func(g ...string) set.Set[string] { return *set.New(g) }

	tests := []struct {
		name   string
		admins *Admins
		caller plugin.Caller
		want   bool
	}{
		{`listed user`, admins, plugin.Caller{User: `alice`}, true},
		{`member of a listed group`, admins, plugin.Caller{User: `bob`, Groups: groups(`data`, `ops`)}, true},
		{`neither`, admins, plugin.Caller{User: `bob`, Groups: groups(`data`)}, false},
		{`no groups`, admins, plugin.Caller{User: `bob`}, false},
		{`user names are case-sensitive`, admins, plugin.Caller{User: `Alice`}, false},
		{`anonymous with a listed group`, admins, plugin.Caller{Groups: groups(`ops`)}, false},
		{`no admins section`, nil, plugin.Caller{User: `alice`}, false},
		{`empty section`, &Admins{}, plugin.Caller{User: `alice`, Groups: groups(`ops`)}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.admins.has(tt.caller); got != tt.want {
				t.Errorf("has(%+v) = %v, want %v", tt.caller, got, tt.want)
			}
		})
	}
}
