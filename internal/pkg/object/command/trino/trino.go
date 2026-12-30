package trino

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/babourine/x/pkg/telemetry"

	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/job"
	"github.com/patterninc/heimdall/pkg/plugin"
)

const (
	finishedState       = `FINISHED`
	defaultPollInterval = 150 // ms
	cancelTimeout       = 10 * time.Second
)

var (
	telemetryPackage     = telemetry.NewPackage(`object/command/trino`)
	telemetryCheckAccess = telemetryPackage.Method(`checkAccess`)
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
	if err := t.pollUntilDone(ctx, req); err != nil {
		// nobody will read the result anymore, so don't leave the query running in trino
		if cancelErr := req.cancel(ctx); cancelErr != nil {
			fmt.Fprintf(r.Stderr, "failed to cancel trino query: %v\n", cancelErr)
		}
		return err
	}

	// return query result
	j.Result = req.result

	// did the query succeed?
	if s := req.state; s != finishedState {
		return fmt.Errorf("query finished with unexpected status: %s", s)
	}

	return nil

}

func (t *commandContext) pollUntilDone(ctx context.Context, req *request) error {

	for req.nextUri != `` {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(t.PollInterval) * time.Millisecond):
		}
		if err := req.poll(ctx); err != nil {
			return err
		}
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
// user sees it; a blocking denial is returned, and the query must not run.
func checkAccess(ctx context.Context, r *plugin.Runtime, j *job.Job, c *cluster.Cluster, query string) error {

	defer telemetryCheckAccess.Latency(time.Now())

	warnings, err := c.CheckQuery(ctx, j.User, query)
	for _, w := range warnings {
		fmt.Fprintf(r.Stderr, "warning: %v\n", w)
	}

	switch {
	case errors.Is(err, cluster.ErrQueryDenied):
		// the check worked, and its answer is no
		telemetryCheckAccess.Success("denied")
		return err
	case err != nil:
		telemetryCheckAccess.Error("check_query")
		return err
	case len(warnings) > 0:
		telemetryCheckAccess.Success("warned")
	default:
		telemetryCheckAccess.Success()
	}

	return nil

}
