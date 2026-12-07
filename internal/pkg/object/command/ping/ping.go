package ping

import (
	"context"
	"fmt"

	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/job"
	"github.com/patterninc/heimdall/pkg/plugin"
	"github.com/patterninc/heimdall/pkg/result"
)

const (
	messageFormat = `Hello, %s!`
)

// Plugin registers this plugin as command.ping.
var Plugin = plugin.CommandPlugin(`ping`, newCommandContext)

// commandContext has no settings: a ping command takes no `context:`.
type commandContext struct{}

func newCommandContext() *commandContext {
	return &commandContext{}
}

// Execute implements the plugin.Handler interface
func (p *commandContext) Execute(ctx context.Context, _ *plugin.Runtime, j *job.Job, _ *cluster.Cluster) (err error) {

	j.Result, err = result.FromMessage(fmt.Sprintf(messageFormat, j.User))
	return

}

// HealthCheck implements the plugin.HealthChecker interface
func (p *commandContext) HealthCheck(_ context.Context, _ *cluster.Cluster) error {
	return nil
}

// Cleanup implements the plugin.Handler interface
func (p *commandContext) Cleanup(ctx context.Context, jobID string, c *cluster.Cluster) error {
	// TODO: Implement cleanup if needed
	return nil
}
