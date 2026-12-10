package ping

import (
	"testing"

	"github.com/patterninc/heimdall/test/pkg/plugintest"
)

// ping takes no settings: any key in its context is an error.
func TestPlugin(t *testing.T) {
	plugintest.RunCommand(t, Plugin, []plugintest.Case[*commandContext]{
		{Name: `no context`, Want: &commandContext{}},
		{Name: `empty context`, Context: map[string]any{}, Want: &commandContext{}},
		{Name: `unknown key`, Context: map[string]any{`greeting`: `hi`}, WantErr: `field greeting not found`},
	})
}
