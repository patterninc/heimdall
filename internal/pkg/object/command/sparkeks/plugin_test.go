package sparkeks

import (
	"testing"

	"github.com/patterninc/heimdall/test/pkg/plugintest"
)

// The namespace defaults to defaultNamespace; the command context sets the rest.
func TestPlugin(t *testing.T) {
	plugintest.RunCommand(t, Plugin, []plugintest.Case[*commandContext]{
		{Name: `no context`, Want: &commandContext{KubeNamespace: defaultNamespace}},
		{Name: `full context`, Context: map[string]any{
			`jobs_uri`:       `s3://bucket/jobs`,
			`wrapper_uri`:    `s3://bucket/wrapper.py`,
			`image`:          `spark:3.5`,
			`event_log_uri`:  `s3://bucket/events`,
			`properties`:     map[string]any{`spark.executor.memory`: `4g`},
			`kube_namespace`: `spark`,
		}, Want: &commandContext{
			JobsURI:       `s3://bucket/jobs`,
			WrapperURI:    `s3://bucket/wrapper.py`,
			Image:         `spark:3.5`,
			EventLogURI:   `s3://bucket/events`,
			Properties:    map[string]string{`spark.executor.memory`: `4g`},
			KubeNamespace: `spark`,
		}},
		{Name: `unknown key`, Context: map[string]any{`nope`: 1}, WantErr: `field nope not found`},
	})
}
