package shell

import (
	"testing"

	"github.com/patterninc/heimdall/test/pkg/plugintest"
)

// The command context is the command line to run.
func TestPlugin(t *testing.T) {
	plugintest.RunCommand(t, Plugin, []plugintest.Case[*commandContext]{
		{Name: `no context`, Want: &commandContext{}},
		{Name: `command`, Context: map[string]any{`command`: []any{`echo`, `hello`}}, Want: &commandContext{Command: []string{`echo`, `hello`}}},
		{Name: `unknown key`, Context: map[string]any{`nope`: 1}, WantErr: `field nope not found`},
	})
}
