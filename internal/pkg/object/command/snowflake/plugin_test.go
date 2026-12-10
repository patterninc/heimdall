package snowflake

import (
	"testing"

	"github.com/patterninc/heimdall/test/pkg/plugintest"
)

// The command context sets the Snowflake role.
func TestPlugin(t *testing.T) {
	plugintest.RunCommand(t, Plugin, []plugintest.Case[*commandContext]{
		{Name: `no context`, Want: &commandContext{}},
		{Name: `role`, Context: map[string]any{`role`: `analyst`}, Want: &commandContext{Role: `analyst`}},
		{Name: `unknown key`, Context: map[string]any{`nope`: 1}, WantErr: `field nope not found`},
	})
}
