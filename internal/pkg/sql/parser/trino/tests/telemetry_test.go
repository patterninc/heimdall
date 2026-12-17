package sql

import (
	"testing"

	"github.com/patterninc/heimdall/internal/pkg/sql/parser/trino"
	"github.com/patterninc/heimdall/test/pkg/telemetrytest"
)

// Every parse records its latency and its outcome, so the two counts agree.
func TestParseAccessTelemetry(t *testing.T) {

	telemetrytest.Start(t)

	labels := []string{`package`, `sql/parser/trino`, `method`, `trinoAccessReceiverParseAccess`}
	count := func(name string) float64 {
		return telemetrytest.Value(t, name, labels...)
	}
	beforeCalls, beforeOK := count(`heimdall_method_duration_microseconds_count`), count(`heimdall_method_counter_success_total`)

	if _, err := trino.NewTrinoAccessReceiver(defaultCatalog).ParseAccess(`select 1 from public.users`); err != nil {
		t.Fatal(err)
	}

	if got := count(`heimdall_method_duration_microseconds_count`) - beforeCalls; got != 1 {
		t.Errorf("latency samples went up by %v, want 1", got)
	}
	if got := count(`heimdall_method_counter_success_total`) - beforeOK; got != 1 {
		t.Errorf("successes went up by %v, want 1", got)
	}

}
