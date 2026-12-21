package header

import (
	"errors"
	"net/http/httptest"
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

func TestGetUserReadsConfiguredHeader(t *testing.T) {
	id, err := newIdentity(t, map[string]any{`header`: `X-Heimdall-User`})
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name   string
		header map[string]string
		want   string
	}{
		{`header set`, map[string]string{`X-Heimdall-User`: `alice`}, `alice`},
		{`header name is case-insensitive`, map[string]string{`x-heimdall-user`: `bob`}, `bob`},
		{`no header is anonymous`, nil, ``},
		{`another header is ignored`, map[string]string{`X-User`: `mallory`}, ``},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(`GET`, `/api/v1/jobs`, nil)
			for k, v := range tt.header {
				r.Header.Set(k, v)
			}
			got, err := id.GetUser(r)
			if err != nil || got != tt.want {
				t.Errorf("GetUser = %q, %v; want %q, nil", got, err, tt.want)
			}
		})
	}
}

func TestInitRequiresHeaderName(t *testing.T) {
	for name, context := range map[string]map[string]any{
		`no context`:   nil,
		`empty header`: {`header`: ``},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := newIdentity(t, context); !errors.Is(err, ErrNoHeader) {
				t.Errorf("got %v, want %v", err, ErrNoHeader)
			}
		})
	}
}
