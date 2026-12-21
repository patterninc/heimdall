package trino

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/hladush/go-telemetry/pkg/telemetry"

	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/job"
	"github.com/patterninc/heimdall/pkg/plugin"
)

const (
	trinoPlugin         = `trino`
	finishedState       = `FINISHED`
	defaultPollInterval = 150 // ms
)

var (
	canBeExecutedMethod = telemetry.NewMethod("canBeExecuted", trinoPlugin)
)

type commandContext struct {
	PollInterval int `yaml:"poll_interval,omitempty" json:"poll_interval,omitempty"`
}

type clusterContext struct {
	Endpoint string `yaml:"endpoint" json:"endpoint"`
	Catalog  string `yaml:"catalog,omitempty" json:"catalog,omitempty"`
}

type jobContext struct {
	Query string `yaml:"query" json:"query"`
}

// Plugin registers this plugin as command.trino.
var Plugin = plugin.CommandPlugin(`trino`, newCommandContext)

// newCommandContext returns the plugin with its defaults; heimdall applies the command's `context:` on top.
func newCommandContext() *commandContext {
	return &commandContext{
		PollInterval: defaultPollInterval,
	}
}

// Execute implements the plugin.Handler interface
func (t *commandContext) Execute(ctx context.Context, r *plugin.Runtime, j *job.Job, c *cluster.Cluster) error {

	// get job context
	jobCtx := &jobContext{}
	if j.Context != nil {
		if err := j.Context.Unmarshal(jobCtx); err != nil {
			return err
		}
	}
	jobCtx.Query = normalizeTrinoQuery(jobCtx.Query)

	if err := checkAccess(ctx, r, j, c, jobCtx.Query); err != nil {
		return err
	}

	// let's submit our query to trino
	req, err := newRequest(ctx, r, j, c, jobCtx)
	if err != nil {
		return err
	}

	// now let's keep pooling until we get the full result...
	for req.nextUri != `` {
		time.Sleep(time.Duration(t.PollInterval) * time.Millisecond)
		if err := req.poll(ctx); err != nil {
			return err
		}
	}

	// return query result
	j.Result = req.result

	// did the query succeed?
	if s := req.state; s != finishedState {
		return fmt.Errorf("query finished with unexpected status: %s", s)
	}

	return nil

}

// HealthCheck implements the plugin.HealthChecker interface
func (t *commandContext) HealthCheck(ctx context.Context, c *cluster.Cluster) error {
	clusterCtx := &clusterContext{}
	if c.Context != nil {
		if err := c.Context.Unmarshal(clusterCtx); err != nil {
			return err
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, clusterCtx.Endpoint+"/v1/info", nil)
	if err != nil {
		return err
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() {
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("trino /v1/info returned status %d", resp.StatusCode)
	}

	return nil
}

func (t *commandContext) Cleanup(ctx context.Context, jobID string, c *cluster.Cluster) error {
	// TODO: Implement cleanup if needed
	return nil
}

// checkAccess runs the query past the cluster's rbacs. A warning goes to the job's stderr, where its
// user sees it, and to the log; a blocking denial is returned, and the query must not run.
func checkAccess(ctx context.Context, r *plugin.Runtime, j *job.Job, c *cluster.Cluster, query string) error {
	defer canBeExecutedMethod.RecordLatency(time.Now())

	warnings, err := c.CheckQuery(ctx, j.User, query)
	for _, w := range warnings {
		fmt.Fprintf(r.Stderr, "warning: %v\n", w)
		canBeExecutedMethod.LogAndCountError(fmt.Errorf("job %s: %w", j.ID, w))
	}
	if err != nil {
		canBeExecutedMethod.LogAndCountError(fmt.Errorf("job %s: %w", j.ID, err))
		return err
	}

	canBeExecutedMethod.CountSuccess()
	return nil
}
