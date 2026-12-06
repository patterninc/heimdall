package heimdall

import (
	"bufio"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// captureStdout runs fn with os.Stdout redirected and returns what was written. Tests in this
// package don't run in parallel, so swapping the global is safe.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	orig := os.Stdout
	os.Stdout = w

	done := make(chan string)
	go func() {
		data, _ := io.ReadAll(r)
		done <- string(data)
	}()

	defer func() {
		os.Stdout = orig
	}()
	fn()
	w.Close()
	os.Stdout = orig
	return <-done
}

// observedLine matches one latency observation from hladush/go-telemetry's console emitter:
//
//	Observe Metric: go_app_telemetry_heimdall_payload_handler_latency, Value: 12.000000
//
// This is the only place that knows that format. The move to babourine/x/pkg/telemetry replaces
// this helper with a /metrics scrape (see TestWantPayloadLatencyPerRequest).
var observedLine = regexp.MustCompile(`^Observe Metric: (\S+), Value: ([0-9.]+)$`)

// observedLatencies returns the values (ms) of every observation whose metric name ends in metric.
func observedLatencies(t *testing.T, out, metric string) []float64 {
	t.Helper()
	var values []float64
	scanner := bufio.NewScanner(strings.NewReader(out))
	for scanner.Scan() {
		m := observedLine.FindStringSubmatch(scanner.Text())
		if m == nil || !strings.HasSuffix(m[1], `_`+metric) {
			continue
		}
		v, err := strconv.ParseFloat(m[2], 64)
		if err != nil {
			t.Fatalf("parse %q: %v", scanner.Text(), err)
		}
		values = append(values, v)
	}
	return values
}

// TestObservedLatencies keeps the latency want honest: an empty result must mean "no
// observation", never "the parser stopped matching the emitter's format".
// It records through the real telemetry method, so a format change in the library fails here.
func TestObservedLatencies(t *testing.T) {
	if emitter := os.Getenv(`METRICS_EMITTER`); emitter != `` && emitter != `console` {
		t.Skipf("METRICS_EMITTER=%s: observations aren't on stdout", emitter)
	}

	out := captureStdout(t, func() {
		payloadHandlerMethod.RecordLatency(time.Now().Add(-52 * time.Millisecond))
		getJobMethod.RecordLatency(time.Now())
	})
	got := observedLatencies(t, out, `payload_handler_latency`)
	if len(got) != 1 || got[0] < 52 {
		t.Errorf("observedLatencies = %v from output %q, want one value >= 52", got, out)
	}
}
