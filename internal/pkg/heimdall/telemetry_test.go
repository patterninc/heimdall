package heimdall

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/babourine/x/pkg/build"

	"github.com/patterninc/heimdall/internal/pkg/janitor"
	"github.com/patterninc/heimdall/pkg/object"
	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/job"
	"github.com/patterninc/heimdall/pkg/object/status"
	"github.com/patterninc/heimdall/pkg/plugin"
	"github.com/patterninc/heimdall/test/pkg/telemetrytest"
)

const (
	jobDuration = `heimdall_job_duration_microseconds`
	jobSuccess  = `heimdall_job_counter_success_total`
	jobErrors   = `heimdall_job_counter_errors_total`

	methodDuration = `heimdall_method_duration_microseconds`
	methodSuccess  = `heimdall_method_counter_success_total`
	methodErrors   = `heimdall_method_counter_errors_total`
)

// runHandler is a command plugin whose Execute returns err, or its context's error once canceled.
type runHandler struct {
	fakeHandler
	err error
}

func (h runHandler) Execute(ctx context.Context, _ *plugin.Runtime, _ *job.Job, _ *cluster.Cluster) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return h.err
}

// Every job run is timed and counted per command and cluster, on buckets from 100ms to 3h, with its
// outcome: a success (tagged canceled when the job was canceled), or an error marked with what failed.
func TestRunJobTelemetry(t *testing.T) {

	telemetrytest.Start(t)

	canceled, cancel := context.WithCancel(context.Background())
	cancel()

	tests := []struct {
		name         string
		ctx          context.Context
		err          error // Execute's
		brokenResult bool  // the result directory can't be created, so the job can't start
		metric       string
		labels       []string
	}{
		{`succeeded`, context.Background(), nil, false, jobSuccess, []string{`tag`, `ok`}},
		{`canceled`, canceled, nil, false, jobSuccess, []string{`tag`, `canceled`}},
		{`plugin fails`, context.Background(), errors.New(`boom`), false, jobErrors, []string{`error`, `plugin`}},
		{`cant start`, context.Background(), nil, true, jobErrors, []string{`error`, `runtime`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			h, _ := newFakeJobs()
			h.Build = &build.Build{}
			h.Janitor = janitor.New()
			h.JobsDirectory = filepath.Join(dir, `jobs`)
			h.ArchiveDirectory = filepath.Join(dir, `archive`)
			h.ResultDirectory = filepath.Join(dir, `result`)
			if tt.brokenResult {
				if err := os.WriteFile(h.ResultDirectory, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}

			cmd := newCommand(`run `+tt.name, status.Active, `alice`, `shell`) // a series of its own
			cl := &cluster.Cluster{Object: object.Object{ID: `cl1`, Name: `cluster ` + tt.name}}
			h.commandHandlers = map[string]plugin.Handler{cmd.ID: runHandler{err: tt.err}}
			j := &job.Job{Object: object.Object{ID: `j1`}, IsSync: true}

			h.runJob(tt.ctx, j, cmd, cl, false)

			// runtime.Close archives the working directory in the background, then removes it: wait,
			// so it doesn't outlive the test
			waitUntil(t, func() bool {
				_, err := os.Stat(filepath.Join(h.JobsDirectory, j.ID))
				return os.IsNotExist(err)
			})

			series := []string{`command`, cmd.Name, `cluster`, cl.Name}
			if got := telemetrytest.Value(t, tt.metric, append(series, tt.labels...)...); got != 1 {
				t.Errorf("%s%v = %v, want 1", tt.metric, tt.labels, got)
			}
			if got := telemetrytest.Value(t, jobDuration+`_count`, series...); got != 1 {
				t.Errorf("%s_count = %v, want 1", jobDuration, got)
			}
			want := append(append([]float64{}, jobDurationBuckets...), math.Inf(1))
			if got := telemetrytest.Buckets(t, jobDuration, series...); !reflect.DeepEqual(got, want) {
				t.Errorf("buckets %v, want %v", got, want)
			}
		})
	}

}

// A request that fails is counted with the status it got, so client mistakes (4xx) and our own
// failures (5xx) can be told apart, and an error-rate alert can select only the 5xx.
func TestPayloadHandlerCountsErrorsByStatus(t *testing.T) {

	telemetrytest.Start(t)

	for _, tt := range []struct {
		name   string
		err    error
		marker string
	}{
		{`bad request`, fmt.Errorf("%w: no criteria", ErrBadRequest), `400`},
		{`not found`, ErrUnknownJobID, `404`},
		{`our failure`, errors.New(`store down`), `500`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			labels := []string{`method`, `payloadHandler`, `error`, tt.marker}
			before := telemetrytest.Value(t, methodErrors, labels...)

			handler := payloadHandler(func(context.Context, *struct{}) (any, error) { return nil, tt.err })
			handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, `/`, nil))

			if got := telemetrytest.Value(t, methodErrors, labels...) - before; got != 1 {
				t.Errorf("%s%v went up by %v, want 1", methodErrors, labels, got)
			}
		})
	}

}

// A result that fails to encode can't turn the response into an error: the 200 header is already
// sent. The failure is counted, and nothing more is written to the response.
func TestPayloadHandlerEncodeFailure(t *testing.T) {

	telemetrytest.Start(t)
	labels := []string{`method`, `payloadHandler`, `error`, `encode`}
	before := telemetrytest.Value(t, methodErrors, labels...)

	handler := payloadHandler(func(context.Context, *struct{}) (any, error) {
		return map[string]any{`unencodable`: make(chan int)}, nil
	})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, `/`, nil))

	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Errorf("response %d %q, want 200 with nothing written after the header", rec.Code, rec.Body)
	}
	if got := telemetrytest.Value(t, methodErrors, labels...) - before; got != 1 {
		t.Errorf("%s%v went up by %v, want 1", methodErrors, labels, got)
	}

}

// Identifying the caller is timed on its own, not with the rest of the request, and counted with
// its outcome: rejected credentials are an identify error, everything else a success.
func TestIdentifyTelemetry(t *testing.T) {

	telemetrytest.Start(t)

	slow := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { time.Sleep(50 * time.Millisecond) })
	for _, tt := range []struct {
		name     string
		identity plugin.Identifier
		metric   string
		labels   []string
	}{
		{`identified`, fakeIdentity{user: testUser}, methodSuccess, []string{`tag`, `ok`}},
		{`anonymous`, nil, methodSuccess, []string{`tag`, `ok`}},
		{`rejected`, fakeIdentity{err: errors.New(`bad token`)}, methodErrors, []string{`error`, `identify`}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			series := []string{`method`, `heimdallIdentify`}
			outcome := append(append([]string{}, series...), tt.labels...)
			count := telemetrytest.Value(t, methodDuration+`_count`, series...)
			sum := telemetrytest.Value(t, methodDuration+`_sum`, series...)
			before := telemetrytest.Value(t, tt.metric, outcome...)

			h := &Heimdall{}
			if tt.identity != nil {
				h.Identity = &plugin.Identity{Identifier: tt.identity}
			}
			h.auth(slow).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, `/`, nil))

			if got := telemetrytest.Value(t, tt.metric, outcome...) - before; got != 1 {
				t.Errorf("%s%v went up by %v, want 1", tt.metric, outcome, got)
			}
			if got := telemetrytest.Value(t, methodDuration+`_count`, series...) - count; got != 1 {
				t.Errorf("identify latency observations: %v, want 1", got)
			}
			if got := telemetrytest.Value(t, methodDuration+`_sum`, series...) - sum; got >= 50000 {
				t.Errorf("identify latency %vµs includes the 50ms handler after it", got)
			}
		})
	}

}

// Every API error response is counted with the status it got, whoever wrote it: a payload handler,
// the router's 404 and 405, or a health check.
func TestWriteAPIErrorCountsByStatus(t *testing.T) {

	telemetrytest.Start(t)

	for err, tag := range map[error]string{
		ErrUnknownEndpoint:     `404`,
		ErrMethodNotAllowed:    `405`,
		errors.New(`it broke`): `500`,
	} {
		labels := []string{`method`, `writeAPIError`, `tag`, tag}
		before := telemetrytest.Value(t, methodSuccess, labels...)

		writeAPIError(httptest.NewRecorder(), err, nil)

		if got := telemetrytest.Value(t, methodSuccess, labels...) - before; got != 1 {
			t.Errorf("%s%v went up by %v, want 1", methodSuccess, labels, got)
		}
	}

}

// The job buckets are the agreed scale: 100ms, 250ms, 500ms, then every second to 10s, every 10s to
// a minute, every minute to 10m, every 10m to an hour, and 1h, 2h, 3h.
func TestJobDurationBuckets(t *testing.T) {

	const s, m, h = 1e6, 60e6, 3600e6
	want := []float64{
		0.1 * s, 0.25 * s, 0.5 * s,
		1 * s, 2 * s, 3 * s, 4 * s, 5 * s, 6 * s, 7 * s, 8 * s, 9 * s, 10 * s,
		20 * s, 30 * s, 40 * s, 50 * s,
		1 * m, 2 * m, 3 * m, 4 * m, 5 * m, 6 * m, 7 * m, 8 * m, 9 * m, 10 * m,
		20 * m, 30 * m, 40 * m, 50 * m,
		1 * h, 2 * h, 3 * h,
	}
	if !reflect.DeepEqual(jobDurationBuckets, want) {
		t.Errorf("buckets %v, want %v", jobDurationBuckets, want)
	}

}
