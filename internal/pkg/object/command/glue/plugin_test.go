package glue

import (
	"testing"

	"github.com/patterninc/heimdall/test/pkg/plugintest"
)

// The command context names the Glue catalog.
func TestPlugin(t *testing.T) {
	plugintest.RunCommand(t, Plugin, []plugintest.Case[*commandContext]{
		{Name: `no context`, Want: &commandContext{}},
		{Name: `catalog`, Context: map[string]any{`catalog_id`: `123456789012`}, Want: &commandContext{CatalogID: `123456789012`}},
		{Name: `unknown key`, Context: map[string]any{`nope`: 1}, WantErr: `field nope not found`},
	})
}
