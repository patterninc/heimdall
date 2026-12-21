package postgres

import (
	"testing"

	"github.com/patterninc/heimdall/test/pkg/plugintest"
)

// postgres takes no settings: any key in its context is an error.
func TestPlugin(t *testing.T) {
	plugintest.RunCommand(t, Plugin, []plugintest.Case[*postgresCommandContext]{
		{Name: `no context`, Want: &postgresCommandContext{}},
		{Name: `empty context`, Context: map[string]any{}, Want: &postgresCommandContext{}},
		{Name: `unknown key`, Context: map[string]any{`role`: `admin`}, WantErr: `field role not found`},
	})
}
