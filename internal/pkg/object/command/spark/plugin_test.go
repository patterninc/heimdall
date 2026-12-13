package spark

import (
	"testing"

	"github.com/patterninc/heimdall/test/pkg/plugintest"
)

// The command context sets where queries, results and logs live, and Spark properties.
func TestPlugin(t *testing.T) {
	logsURI, wrapperURI := `s3://bucket/logs`, `s3://bucket/wrapper.py`
	plugintest.RunCommand(t, Plugin, []plugintest.Case[*commandContext]{
		{Name: `no context`, Want: &commandContext{}},
		{Name: `full context`, Context: map[string]any{
			`queries_uri`: `s3://bucket/queries`,
			`results_uri`: `s3://bucket/results`,
			`logs_uri`:    `s3://bucket/logs`,
			`wrapper_uri`: `s3://bucket/wrapper.py`,
			`properties`:  map[string]any{`spark.executor.memory`: `4g`},
		}, Want: &commandContext{
			QueriesURI: `s3://bucket/queries`,
			ResultsURI: `s3://bucket/results`,
			LogsURI:    &logsURI,
			WrapperURI: &wrapperURI,
			Properties: map[string]string{`spark.executor.memory`: `4g`},
		}},
		{Name: `unknown key`, Context: map[string]any{`nope`: 1}, WantErr: `field nope not found`},
	})
}
