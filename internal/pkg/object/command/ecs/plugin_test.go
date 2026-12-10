package ecs

import (
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ecs/types"

	"github.com/patterninc/heimdall/pkg/duration"

	"github.com/patterninc/heimdall/test/pkg/plugintest"
)

// Defaults apply without a context; the README example decodes, overrides keyed by AWS field names in lowercase.
func TestPlugin(t *testing.T) {
	plugintest.RunCommand(t, Plugin, []plugintest.Case[*commandContext]{
		{Name: `no context`, Want: newCommandContext()},
		{Name: `README example`, Context: map[string]any{
			`task_definition_template`: `/path/to/task-definition.json`,
			`task_count`:               3,
			`container_overrides`: []any{map[string]any{
				`name`:        `main`,
				`command`:     []any{`/usr/local/bin/my-script.sh`, `arg1`},
				`environment`: []any{map[string]any{`name`: `ENV_VAR`, `value`: `value`}},
			}},
			`polling_interval`: `10s`,
			`timeout`:          `2h`,
			`max_fail_count`:   3,
			`tags`:             map[string]any{`env`: `prod`},
		}, Want: &commandContext{
			TaskDefinitionTemplate: `/path/to/task-definition.json`,
			TaskCount:              3,
			ContainerOverrides: []types.ContainerOverride{{
				Name:        aws.String(`main`),
				Command:     []string{`/usr/local/bin/my-script.sh`, `arg1`},
				Environment: []types.KeyValuePair{{Name: aws.String(`ENV_VAR`), Value: aws.String(`value`)}},
			}},
			PollingInterval: duration.Duration(10 * time.Second),
			Timeout:         duration.Duration(2 * time.Hour),
			MaxFailCount:    3,
			Tags:            map[string]string{`env`: `prod`},
		}},
		{Name: `camelCase override key`, Context: map[string]any{
			`container_overrides`: []any{map[string]any{`name`: `main`, `memoryReservation`: 512}},
		}, WantErr: `field memoryReservation not found`},
		{Name: `unknown key`, Context: map[string]any{`nope`: 1}, WantErr: `field nope not found`},
	})
}
