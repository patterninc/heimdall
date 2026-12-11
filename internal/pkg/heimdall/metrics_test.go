package heimdall

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/babourine/x/pkg/config"

	"github.com/patterninc/heimdall/test/pkg/telemetrytest"
)

func init() {
	// this package's tests serve metrics with the server's own start
	telemetrytest.Starter = func(address string) error {
		return (&Metrics{Address: address}).start()
	}
}

// loadAndValidate parses config, with a store section and an empty plugin directory, and validates it.
func loadAndValidate(t *testing.T, conf string) (*Heimdall, error) {

	t.Helper()

	dir := t.TempDir()
	path := filepath.Join(dir, `heimdall.yaml`)
	if err := os.WriteFile(path, []byte(conf+"\n"+testStore+"plugin_directory: "+dir+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	h := New()
	if err := config.LoadYAMLStrict(path, h); err != nil {
		return nil, err
	}

	return h, h.validate()

}

// `metrics:` sets where heimdall serves /metrics. Without it the default applies; a section that
// names nothing keeps the default too; an address that can't be listened on fails validate.
func TestValidateMetrics(t *testing.T) {
	tests := []struct {
		name     string
		config   string
		wantAddr string // when valid
		wantErr  string // empty: valid
	}{
		{`no section`, ``, `:9091`, ``},
		{`empty section`, "metrics:\n", `:9091`, ``},
		{`empty mapping`, "metrics: {}\n", `:9091`, ``},
		{`address`, "metrics:\n  address: 127.0.0.1:9191\n", `127.0.0.1:9191`, ``},
		{`no port`, "metrics:\n  address: 127.0.0.1\n", ``, `metrics: address "127.0.0.1"`},
		{`port out of range`, "metrics:\n  address: :70000\n", ``, `metrics: address ":70000"`},
		{`port by name`, "metrics:\n  address: :http\n", ``, `metrics: address ":http"`},
		{`unknown key`, "metrics:\n  port: 9091\n", ``, `field port not found`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, err := loadAndValidate(t, tt.config)
			if tt.wantErr != `` {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("got %v, want an error containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("validate: %v", err)
			}
			if h.Metrics.Address != tt.wantAddr {
				t.Errorf("address = %q, want %q", h.Metrics.Address, tt.wantAddr)
			}
		})
	}
}

// start serves every metric at its address under the heimdall prefix, from the moment it returns.
// This package's tests start the exporter with it (see init), so a scrape shows what it serves.
func TestMetricsStart(t *testing.T) {

	telemetrytest.Start(t)

	telemetryHeimdallIdentify.Latency(time.Now())

	if got := telemetrytest.Find(t, `heimdall_method_duration_microseconds_count`, `method`, `heimdallIdentify`); len(got) == 0 {
		t.Error("heimdall_method_duration_microseconds_count{method=heimdallIdentify} not served")
	}

}
