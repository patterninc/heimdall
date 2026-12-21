package trino

import (
	"testing"

	"github.com/patterninc/heimdall/test/pkg/plugintest"
)

// The poll interval defaults to defaultPollInterval and the command context can set it.
func TestPlugin(t *testing.T) {
	plugintest.RunCommand(t, Plugin, []plugintest.Case[*commandContext]{
		{Name: `no context`, Want: &commandContext{PollInterval: defaultPollInterval}},
		{Name: `poll interval`, Context: map[string]any{`poll_interval`: 2000}, Want: &commandContext{PollInterval: 2000}},
		{Name: `unknown key`, Context: map[string]any{`nope`: 1}, WantErr: `field nope not found`},
	})
}
