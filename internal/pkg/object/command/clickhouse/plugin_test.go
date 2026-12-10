package clickhouse

import (
	"testing"

	"github.com/patterninc/heimdall/test/pkg/plugintest"
)

// The command context holds the ClickHouse credentials.
func TestPlugin(t *testing.T) {
	plugintest.RunCommand(t, Plugin, []plugintest.Case[*commandContext]{
		{Name: `no context`, Want: &commandContext{}},
		{Name: `credentials`, Context: map[string]any{`username`: `heimdall`, `password`: `secret`}, Want: &commandContext{Username: `heimdall`, Password: `secret`}},
		{Name: `unknown key`, Context: map[string]any{`nope`: 1}, WantErr: `field nope not found`},
	})
}
