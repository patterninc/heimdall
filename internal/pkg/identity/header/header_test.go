package header

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	heimdallContext "github.com/patterninc/heimdall/pkg/context"
	"github.com/patterninc/heimdall/pkg/plugin"
)

func newIdentity(t *testing.T, context map[string]any) (*plugin.Identity, error) {
	t.Helper()
	r, err := plugin.NewRegistry(Plugin)
	if err != nil {
		t.Fatal(err)
	}
	id := &plugin.Identity{Config: plugin.Config{Plugin: `header`}}
	if context != nil {
		c := heimdallContext.Context(context)
		id.Context = &c
	}
	return id, id.Build(r)
}

func TestIdentifyReadsConfiguredHeaders(t *testing.T) {
	withGroups, err := newIdentity(t, map[string]any{`user_header`: `X-Heimdall-User`, `groups_header`: `X-Heimdall-Groups`})
	if err != nil {
		t.Fatal(err)
	}
	userOnly, err := newIdentity(t, map[string]any{`user_header`: `X-Heimdall-User`})
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name       string
		id         *plugin.Identity
		header     http.Header
		wantUser   string
		wantGroups []string // nil: no groups reported
	}{
		{`user header set`, userOnly, http.Header{`X-Heimdall-User`: {`alice`}}, `alice`, nil},
		{`header name is case-insensitive`, userOnly, http.Header{`x-heimdall-user`: {`bob`}}, `bob`, nil},
		{`no header is anonymous`, userOnly, nil, ``, nil},
		{`another header is ignored`, userOnly, http.Header{`X-User`: {`mallory`}}, ``, nil},
		{`groups header not configured`, userOnly, http.Header{`X-Heimdall-User`: {`alice`}, `X-Heimdall-Groups`: {`ops`}}, `alice`, nil},
		{`no groups header`, withGroups, http.Header{`X-Heimdall-User`: {`alice`}}, `alice`, []string{}},
		{`comma-separated groups`, withGroups, http.Header{`X-Heimdall-User`: {`alice`}, `X-Heimdall-Groups`: {`ops,data`}}, `alice`, []string{`data`, `ops`}},
		{`spaces and blanks dropped`, withGroups, http.Header{`X-Heimdall-User`: {`alice`}, `X-Heimdall-Groups`: {` ops , ,data,`}}, `alice`, []string{`data`, `ops`}},
		{`repeated headers merged`, withGroups, http.Header{`X-Heimdall-User`: {`alice`}, `X-Heimdall-Groups`: {`ops`, `data,ops`}}, `alice`, []string{`data`, `ops`}},
		{`groups without a user are anonymous`, withGroups, http.Header{`X-Heimdall-Groups`: {`ops`}}, ``, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(`GET`, `/api/v1/jobs`, nil)
			for k, values := range tt.header {
				for _, v := range values {
					r.Header.Add(k, v)
				}
			}
			got, err := tt.id.Identify(r)
			if err != nil || got.User != tt.wantUser {
				t.Fatalf("Identify = %+v, %v; want user %q, nil", got, err, tt.wantUser)
			}
			if tt.wantGroups == nil {
				if got.Groups != nil {
					t.Errorf("groups = %v, want none reported", got.Groups.Slice())
				}
				return
			}
			gotGroups := got.Groups.Slice()
			slices.Sort(gotGroups)
			if !slices.Equal(gotGroups, tt.wantGroups) {
				t.Errorf("groups = %v, want %v", gotGroups, tt.wantGroups)
			}
		})
	}
}

func TestInitRequiresHeaderName(t *testing.T) {
	for name, context := range map[string]map[string]any{
		`no context`:         nil,
		`empty header`:       {`user_header`: ``},
		`only groups header`: {`groups_header`: `X-Heimdall-Groups`},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := newIdentity(t, context); !errors.Is(err, ErrNoHeader) {
				t.Errorf("got %v, want %v", err, ErrNoHeader)
			}
		})
	}
}

// The setting was called header before 2.0.0; a config that still uses it fails to load.
func TestOldHeaderSettingRejected(t *testing.T) {
	_, err := newIdentity(t, map[string]any{`header`: `X-Heimdall-User`})
	if err == nil || !strings.Contains(err.Error(), `field header not found`) {
		t.Errorf("got %v, want an unknown-field error", err)
	}
}
