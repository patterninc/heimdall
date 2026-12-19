// Package health is the api plugin that answers a load balancer's health check: heimdall is up and
// its store answers a query. See plugins/api/health/README.md.
package health

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/babourine/x/pkg/telemetry"

	"github.com/patterninc/heimdall/pkg/plugin"
)

const (
	defaultQuery    = `select 1 from cluster_statuses`
	defaultResponse = `{"status":"ok"}`
	failedResponse  = `{"status":"error"}`

	// queryTimeout keeps a slow database from holding the check past a load balancer's own timeout
	queryTimeout = 2 * time.Second
)

var ErrQueryRequired = errors.New(`health: query must not be empty`)

// Plugin registers this plugin as api.health.
var Plugin = plugin.APIPlugin(`health`, New)

var (
	telemetryPackage            = telemetry.NewPackage(`api/health`)
	telemetryHealthCheckHandler = telemetryPackage.Method(`healthCheckHandler`)
)

// Health runs Query on the store's database and answers Response when the first column of its
// first row is 1.
type Health struct {
	Query    string `yaml:"query"`
	Response string `yaml:"response"`
}

// New returns the plugin with its defaults: the query and response the config doesn't name.
func New() *Health {
	return &Health{Query: defaultQuery, Response: defaultResponse}
}

// Init rejects an empty query.
func (h *Health) Init() error {
	if h.Query == `` {
		return ErrQueryRequired
	}
	return nil
}

// Handler answers GET and HEAD from the store's database, which must be a SQL one.
func (h *Health) Handler(host plugin.Host) (http.Handler, error) {

	db, err := host.Store.DB()
	if err != nil {
		return nil, err
	}

	return &checkHandler{db: db, query: h.Query, response: h.Response}, nil

}

type checkHandler struct {
	db       *sql.DB
	query    string
	response string
}

func (c *checkHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {

	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set(`Allow`, `GET, HEAD`)
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}

	if err := c.check(r.Context()); err != nil {
		// the reason stays in the metrics: an anonymous caller learns only that it failed
		write(w, http.StatusServiceUnavailable, failedResponse)
		return
	}

	write(w, http.StatusOK, c.response)

}

// check runs the query and wants 1 in the first column of its first row.
func (c *checkHandler) check(ctx context.Context) error {

	defer telemetryHealthCheckHandler.Latency(time.Now())

	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()

	var got int64
	if err := c.db.QueryRowContext(ctx, c.query).Scan(&got); err != nil {
		telemetryHealthCheckHandler.Error("query")
		return err
	}
	if got != 1 {
		telemetryHealthCheckHandler.Error("not_one")
		return errors.New(`health: the query didn't return 1`)
	}

	telemetryHealthCheckHandler.Success()

	return nil

}

// write sends body as JSON when it is JSON, as plain text otherwise.
func write(w http.ResponseWriter, status int, body string) {
	contentType := `text/plain; charset=utf-8`
	if json.Valid([]byte(body)) {
		contentType = `application/json`
	}
	w.Header().Set(`Content-Type`, contentType)
	w.WriteHeader(status)
	w.Write([]byte(body))
}
