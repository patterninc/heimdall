package clickhouse

import (
	"context"
	"fmt"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/babourine/x/pkg/telemetry"

	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/job"
	"github.com/patterninc/heimdall/pkg/object/job/status"
	"github.com/patterninc/heimdall/pkg/plugin"
	"github.com/patterninc/heimdall/pkg/result"
	"github.com/patterninc/heimdall/pkg/result/column"
)

type commandContext struct {
	Username string `yaml:"username,omitempty" json:"username,omitempty"`
	Password string `yaml:"password,omitempty" json:"password,omitempty"`
}

type clusterContext struct {
	Endpoints []string `yaml:"endpoints" json:"endpoints"`
	Database  string   `yaml:"database,omitempty" json:"database,omitempty"`
}

type jobContext struct {
	Query        string            `yaml:"query" json:"query"`
	Params       map[string]string `yaml:"params,omitempty" json:"params,omitempty"`
	ReturnResult bool              `yaml:"return_result,omitempty" json:"return_result,omitempty"`
	conn         driver.Conn
}

var (
	dummyRowsInstance                       = dummyRows()
	telemetryPackage                        = telemetry.NewPackage(`object/command/clickhouse`)
	telemetryCommandContextExecute          = telemetryPackage.Method(`commandContextExecute`)
	telemetryCommandContextCreateJobContext = telemetryPackage.Method(`commandContextCreateJobContext`)
	telemetryCollectResults                 = telemetryPackage.Method(`collectResults`)
)

// Plugin registers this plugin as command.clickhouse.
var Plugin = plugin.CommandPlugin(`clickhouse`, newCommandContext)

// newCommandContext returns the plugin with its defaults; heimdall applies the command's `context:` on top.
func newCommandContext() *commandContext {
	return &commandContext{}
}

// Execute implements the plugin.Handler interface
func (cmd *commandContext) Execute(ctx context.Context, r *plugin.Runtime, j *job.Job, c *cluster.Cluster) error {

	defer telemetryCommandContextExecute.Latency(time.Now())

	jobContext, err := cmd.createJobContext(ctx, j, c)
	if err != nil {
		telemetryCommandContextExecute.Error("create_job_context")
		return err
	}
	// clickhouse.Open returns a connection pool backed by goroutines and sockets;
	// it must be closed on every exit path or each job leaks a pool (goroutine + fd growth).
	// driver.Conn.Close is safe to call on an already-closed pool.
	defer func() {
		if jobContext.conn != nil {
			_ = jobContext.conn.Close()
		}
	}()

	rows, err := jobContext.execute(ctx)
	if err != nil {
		telemetryCommandContextExecute.Error("execute")
		return err
	}
	res, err := collectResults(rows)
	if err != nil {
		telemetryCommandContextExecute.Error("collect_results")
		return err
	}
	j.Result = res
	j.Status = status.Succeeded

	telemetryCommandContextExecute.Success()

	return nil
}

func (cmd *commandContext) createJobContext(ctx context.Context, j *job.Job, c *cluster.Cluster) (*jobContext, error) {

	defer telemetryCommandContextCreateJobContext.Latency(time.Now())

	// get cluster context
	clusterCtx := &clusterContext{}
	if c.Context != nil {
		if err := c.Context.Unmarshal(clusterCtx); err != nil {
			telemetryCommandContextCreateJobContext.Error("unmarshal_cluster_context")
			return nil, fmt.Errorf("failed to unmarshal cluster context: %v", err)
		}
	}

	// get job context
	jobCtx := &jobContext{}
	if j.Context != nil {
		if err := j.Context.Unmarshal(jobCtx); err != nil {
			telemetryCommandContextCreateJobContext.Error("unmarshal_job_context")
			return nil, fmt.Errorf("failed to unmarshal job context: %v", err)
		}
	}

	conn, err := clickhouse.Open(&clickhouse.Options{
		Addr: clusterCtx.Endpoints,
		Auth: clickhouse.Auth{
			Database: clusterCtx.Database,
			Username: cmd.Username,
			Password: cmd.Password,
		},
		ReadTimeout: time.Hour,
	})
	if err != nil {
		telemetryCommandContextCreateJobContext.Error("open_connection")
		return nil, fmt.Errorf("failed to open ClickHouse connection: %v", err)
	}
	jobCtx.conn = conn

	telemetryCommandContextCreateJobContext.Success()

	return jobCtx, nil
}

func (j *jobContext) execute(ctx context.Context) (driver.Rows, error) {
	var args []any
	for k, v := range j.Params {
		args = append(args, clickhouse.Named(k, v))
	}
	if j.ReturnResult {
		return j.conn.Query(ctx, j.Query, args...)
	}
	return dummyRowsInstance, j.conn.Exec(ctx, j.Query, args...)

}

func collectResults(rows driver.Rows) (*result.Result, error) {

	defer telemetryCollectResults.Latency(time.Now())
	defer rows.Close()

	cols := rows.Columns()
	colTypes := rows.ColumnTypes()

	out := &result.Result{
		Columns: make([]*column.Column, len(cols)),
		Data:    make([][]any, 0, 128),
	}
	for i, c := range cols {
		base, _ := unwrapCHType(colTypes[i].DatabaseTypeName())
		columnTypeName := colTypes[i].DatabaseTypeName()
		if val, ok := chTypeToResultTypeName[base]; ok {
			columnTypeName = val
		}
		out.Columns[i] = &column.Column{
			Name: c,
			Type: column.Type(columnTypeName),
		}
	}

	// For each column we keep: scan target and a reader that returns a normalized interface{}

	for rows.Next() {
		scanTargets := make([]any, len(cols))
		readers := make([]func() any, len(cols))

		for i, ct := range colTypes {
			base, nullable := unwrapCHType(ct.DatabaseTypeName())

			if handler, ok := chTypeHandlers[base]; ok {
				scanTargets[i], readers[i] = handler(nullable)
			} else {
				// Fallback (covers unknown + legacy decimal detection)
				scanTargets[i], readers[i] = handleDefault(nullable)
			}
		}

		if err := rows.Scan(scanTargets...); err != nil {
			telemetryCollectResults.Error("row_scan")
			return nil, fmt.Errorf("row scan error: %w", err)
		}

		row := make([]any, len(cols))
		for i := range readers {
			row[i] = readers[i]()
		}
		out.Data = append(out.Data, row)
	}
	// an error that ends iteration early must not pass for a complete result
	if err := rows.Err(); err != nil {
		telemetryCollectResults.Error("rows")
		return nil, fmt.Errorf("reading rows: %w", err)
	}

	telemetryCollectResults.Success()

	return out, nil
}

// HealthCheck implements the plugin.HealthChecker interface
func (cmd *commandContext) HealthCheck(ctx context.Context, c *cluster.Cluster) error {
	clusterCtx := &clusterContext{}
	if c.Context != nil {
		if err := c.Context.Unmarshal(clusterCtx); err != nil {
			return err
		}
	}

	conn, err := clickhouse.Open(&clickhouse.Options{
		Addr: clusterCtx.Endpoints,
		Auth: clickhouse.Auth{
			Database: clusterCtx.Database,
			Username: cmd.Username,
			Password: cmd.Password,
		},
	})
	if err != nil {
		return err
	}
	defer conn.Close()

	return conn.Ping(ctx)
}

func (cmd *commandContext) Cleanup(ctx context.Context, jobID string, c *cluster.Cluster) error {
	// No cleanup needed. CLickhouse queries should always be synchronous.
	return nil
}
