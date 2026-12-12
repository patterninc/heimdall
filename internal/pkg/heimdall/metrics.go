package heimdall

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"time"

	"github.com/babourine/x/pkg/telemetry"
)

const (
	defaultMetricsAddress = `:9091`
	metricsPrefix         = `heimdall` // every metric's name starts with it: heimdall_...
	metricsStopTimeout    = 5 * time.Second
)

var (
	errMetricsAddress = errors.New(`want host:port, port 1-65535`)
)

// Metrics is the `metrics:` config section: where heimdall serves /metrics for Prometheus. It has
// its own port, apart from the API.
type Metrics struct {
	Address string `yaml:"address,omitempty" json:"address,omitempty"`
}

// check applies the default address and checks it. It does no I/O.
func (m *Metrics) check() error {

	if m.Address == `` {
		m.Address = defaultMetricsAddress
	}

	_, port, err := net.SplitHostPort(m.Address)
	if err != nil {
		return fmt.Errorf("address %q: %w", m.Address, errMetricsAddress)
	}
	if p, err := strconv.Atoi(port); err != nil || p < 1 || p > 65535 {
		return fmt.Errorf("address %q: %w", m.Address, errMetricsAddress)
	}

	return nil

}

// start serves /metrics at the address. Samples recorded before it are dropped, so the server
// starts it before anything it measures runs.
func (m *Metrics) start() error {

	err := telemetry.New(telemetry.Prometheus,
		telemetry.WithAddress(m.Address),
		telemetry.WithPrefix(metricsPrefix),
		telemetry.WithErrorLogger(slog.NewLogLogger(slog.Default().Handler(), slog.LevelWarn)),
	)
	if err != nil {
		return fmt.Errorf("metrics: %w", err)
	}

	return nil

}

// stop stops serving /metrics, waiting up to metricsStopTimeout for a scrape in progress.
func (m *Metrics) stop() {

	ctx, cancel := context.WithTimeout(context.Background(), metricsStopTimeout)
	defer cancel()

	if err := telemetry.Shutdown(ctx); err != nil {
		slog.Warn(`metrics: stop`, `error`, err.Error())
	}

}
