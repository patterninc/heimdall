package heimdall

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/babourine/x/pkg/set"

	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/command"
	"github.com/patterninc/heimdall/pkg/object/job"
	"github.com/patterninc/heimdall/pkg/object/status"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// These tests drive h.router() with httptest on the paths that never reach the database.
// newTestHeimdall leaves Database nil on purpose: a test that wanders into the DB panics.

const (
	testCommandID = `test-0.0.1`
	testClusterID = `local-0.0.1`
	testUser      = `alice@heimdall`
)

// fakeIdentity stands in for the identity plugin (normally a .so).
type fakeIdentity struct {
	user   string
	groups []string
	err    error
}

func (a fakeIdentity) Identify(*http.Request) (plugin.Caller, error) {
	caller := plugin.Caller{User: a.user}
	if a.groups != nil {
		caller.Groups = *set.New(a.groups)
	}
	return caller, a.err
}

// fakeHandler is a command plugin with no health check support.
type fakeHandler struct{}

func (fakeHandler) Execute(context.Context, *plugin.Runtime, *job.Job, *cluster.Cluster) error {
	return errors.New(`fakeHandler: Execute is not used by these tests`)
}

func (fakeHandler) Cleanup(context.Context, string, *cluster.Cluster) error { return nil }

// fakeChecker is a command plugin whose health check takes delay, then returns err.
type fakeChecker struct {
	fakeHandler
	err   error
	delay time.Duration
}

func (c fakeChecker) HealthCheck(context.Context, *cluster.Cluster) error {
	time.Sleep(c.delay)
	return c.err
}

// testSetup describes the one command and one cluster a test server gets.
type testSetup struct {
	identity       plugin.Identifier // nil: no identity plugin configured
	handler        plugin.Handler    // nil: fakeHandler
	healthCheck    bool              // cluster health_check
	allowedCallers []string          // command allowed_callers
}

// newTestHeimdall builds a Heimdall with one command (type:test) that runs on one cluster
// (type:local), initialised the way Init does it, without plugins or a database.
func newTestHeimdall(t *testing.T, s testSetup) *Heimdall {
	t.Helper()

	cmd := &command.Command{
		Plugin:      `fake`,
		ClusterTags: set.New([]string{`type:local`}),
	}
	cmd.Name, cmd.Version, cmd.Tags = testCommandID, `0.0.1`, set.New([]string{`type:test`})
	if len(s.allowedCallers) > 0 {
		cmd.AllowedCallers = set.New(s.allowedCallers)
	}
	if err := cmd.Init(); err != nil {
		t.Fatalf("command init: %v", err)
	}

	cl := &cluster.Cluster{HealthCheck: s.healthCheck}
	cl.Name, cl.Version, cl.Tags = testClusterID, `0.0.1`, set.New([]string{`type:local`})
	if err := cl.Init(); err != nil {
		t.Fatalf("cluster init: %v", err)
	}

	handler := s.handler
	if handler == nil {
		handler = fakeHandler{}
	}

	h := &Heimdall{
		Server:          New().Server, // production defaults
		Commands:        command.Commands{cmd.ID: cmd},
		Clusters:        cluster.Clusters{cl.ID: cl},
		commandHandlers: map[string]plugin.Handler{cmd.ID: handler},
	}
	if s.identity != nil {
		h.Identity = &plugin.Identity{Identifier: s.identity}
	}
	return h
}

// serve sends one request through the router and returns the recorded response.
func serve(t *testing.T, h *Heimdall, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.router().ServeHTTP(rec, req)
	return rec
}

// apiError decodes an API error body, failing the test unless it has an error message.
func apiError(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body[`error`] == `` {
		t.Fatalf("want a JSON error body, got status %d: %s", rec.Code, rec.Body)
	}
	return body[`error`]
}

// a job that resolves to the test command on the test cluster
const testJobBody = `{"name":"j","version":"0.0.1","command_criteria":["type:test"],"cluster_criteria":["type:local"]}`

func TestAuthMiddleware(t *testing.T) {
	// the /metrics proxy targets 127.0.0.1$PROMETHEUS_ADDRESS; port 1 has no listener anywhere, so a
	// scrape that gets past auth deterministically ends in 502
	t.Setenv(`PROMETHEUS_ADDRESS`, `:1`)

	tests := []struct {
		name     string
		identity plugin.Identifier
		method   string
		path     string
		body     string
		want     int
	}{
		{
			// a 403 from the allowlist proves the plugin's user reached the handler
			name:     `plugin user reaches the handler`,
			identity: fakeIdentity{user: `mallory@heimdall`},
			method:   http.MethodPost, path: `/api/v1/job`, body: testJobBody,
			want: http.StatusForbidden,
		},
		{
			name:     `write without a user`,
			identity: fakeIdentity{},
			method:   http.MethodPost, path: `/api/v1/job`, body: testJobBody,
			want: http.StatusUnauthorized,
		},
		{
			name:   `write with no auth configured`,
			method: http.MethodPost, path: `/api/v1/job`, body: testJobBody,
			want: http.StatusUnauthorized,
		},
		{
			name:     `read without a user`,
			identity: fakeIdentity{},
			method:   http.MethodGet, path: `/api/v1/clusters/health`,
			want: http.StatusOK,
		},
		{
			// a proxy may pass /metrics unauthenticated: no credentials is anonymous, not an error.
			// 502 is the metrics proxy finding no exporter in tests: the scrape got past auth.
			name:     `metrics scrape without credentials`,
			identity: fakeIdentity{},
			method:   http.MethodGet, path: `/metrics`,
			want: http.StatusBadGateway,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newTestHeimdall(t, testSetup{identity: tt.identity, allowedCallers: []string{testUser}})
			if rec := serve(t, h, tt.method, tt.path, tt.body); rec.Code != tt.want {
				t.Errorf("%s %s: status %d, want %d; body: %s", tt.method, tt.path, rec.Code, tt.want, rec.Body)
			}
		})
	}
}

func TestSubmitJobRejectedBeforeDatabase(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		wantStatus int // 0: any error status; the exact code isn't pinned
	}{
		{name: `caller not in allowed_callers`, body: testJobBody, wantStatus: http.StatusForbidden},
		{name: `no command matches`, body: `{"name":"j","command_criteria":["type:nope"],"cluster_criteria":["type:local"]}`},
		{name: `malformed body`, body: `{"name":`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newTestHeimdall(t, testSetup{
				identity:       fakeIdentity{user: `mallory@heimdall`},
				allowedCallers: []string{testUser},
			})
			rec := serve(t, h, http.MethodPost, `/api/v1/job`, tt.body)
			apiError(t, rec)
			if tt.wantStatus != 0 && rec.Code != tt.wantStatus {
				t.Errorf("status %d, want %d", rec.Code, tt.wantStatus)
			}
			if rec.Code < 400 {
				t.Errorf("status %d, want an error", rec.Code)
			}
		})
	}
}

func TestClustersHealth(t *testing.T) {
	tests := []struct {
		name        string
		handler     plugin.Handler
		healthCheck bool
		wantCode    int
		wantStatus  string // the one check's status; "" means no checks
	}{
		{name: `healthy`, handler: fakeChecker{}, healthCheck: true, wantCode: http.StatusOK, wantStatus: healthStatusOK},
		{name: `failing probe`, handler: fakeChecker{err: errors.New(`down`)}, healthCheck: true, wantCode: http.StatusServiceUnavailable, wantStatus: healthStatusError},
		{name: `plugin without health checks`, handler: fakeHandler{}, healthCheck: true, wantCode: http.StatusOK, wantStatus: healthStatusUnchecked},
		{name: `cluster health_check off`, handler: fakeChecker{}, healthCheck: false, wantCode: http.StatusOK},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newTestHeimdall(t, testSetup{handler: tt.handler, healthCheck: tt.healthCheck})
			rec := serve(t, h, http.MethodGet, `/api/v1/clusters/health`, ``)
			if rec.Code != tt.wantCode {
				t.Fatalf("status %d, want %d; body: %s", rec.Code, tt.wantCode, rec.Body)
			}

			var got healthChecksResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("decode: %v; body: %s", err, rec.Body)
			}
			if got.Healthy != (tt.wantCode == http.StatusOK) {
				t.Errorf("healthy = %v with status %d", got.Healthy, rec.Code)
			}
			switch {
			case tt.wantStatus == `` && len(got.Checks) != 0:
				t.Errorf("checks = %+v, want none", got.Checks)
			case tt.wantStatus != `` && (len(got.Checks) != 1 || got.Checks[0].Status != tt.wantStatus || got.Checks[0].ClusterID != testClusterID):
				t.Errorf("checks = %+v, want one %q check for %s", got.Checks, tt.wantStatus, testClusterID)
			}
		})
	}
}

func TestClusterHealth(t *testing.T) {
	t.Run(`healthy`, func(t *testing.T) {
		h := newTestHeimdall(t, testSetup{handler: fakeChecker{}, healthCheck: true})
		rec := serve(t, h, http.MethodGet, `/api/v1/cluster/`+testClusterID+`/health`, ``)
		if rec.Code != http.StatusOK {
			t.Fatalf("status %d, want 200; body: %s", rec.Code, rec.Body)
		}
	})

	t.Run(`health_check off`, func(t *testing.T) {
		h := newTestHeimdall(t, testSetup{handler: fakeChecker{}, healthCheck: false})
		rec := serve(t, h, http.MethodGet, `/api/v1/cluster/`+testClusterID+`/health`, ``)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("status %d, want 400: the client asked for a check this cluster doesn't offer", rec.Code)
		}
		if msg := apiError(t, rec); !strings.Contains(msg, `not enabled`) {
			t.Errorf("error %q, want it to say health checks are not enabled", msg)
		}
	})

	t.Run(`inactive cluster`, func(t *testing.T) {
		h := newTestHeimdall(t, testSetup{handler: fakeChecker{}, healthCheck: true})
		h.Clusters[testClusterID].Status = status.Inactive
		rec := serve(t, h, http.MethodGet, `/api/v1/cluster/`+testClusterID+`/health`, ``)
		apiError(t, rec)
	})
}

// TestRouteTable pins which route every API request resolves to, without calling handlers (so no
// database is needed). It covers each route plus the web UI's calls (web/src/app/api).
func TestRouteTable(t *testing.T) {
	api := newTestHeimdall(t, testSetup{}).apiMux()

	for _, tt := range []struct{ method, path, route string }{
		{http.MethodGet, `/api/v1/job/statuses`, `/api/v1/job/statuses`},
		{http.MethodGet, `/api/v1/job/j1/status`, `/api/v1/job/{id}/status`},
		{http.MethodPost, `/api/v1/job/j1/cancel`, `/api/v1/job/{id}/cancel`},
		{http.MethodGet, `/api/v1/job/j1/stdout`, `/api/v1/job/{id}/{file}`},
		{http.MethodGet, `/api/v1/job/j1/stderr`, `/api/v1/job/{id}/{file}`},
		{http.MethodGet, `/api/v1/job/j1/result`, `/api/v1/job/{id}/{file}`},
		{http.MethodGet, `/api/v1/job/j1`, `/api/v1/job/{id}`},
		{http.MethodGet, `/api/v1/jobs`, `/api/v1/jobs`},
		{http.MethodGet, `/api/v1/jobs?name=j1&limit=10`, `/api/v1/jobs`},
		{http.MethodPost, `/api/v1/job`, `/api/v1/job`},
		{http.MethodGet, `/api/v1/command/statuses`, `/api/v1/command/statuses`},
		{http.MethodGet, `/api/v1/command/c1/status`, `/api/v1/command/{id}/status`},
		{http.MethodPut, `/api/v1/command/c1/status`, `/api/v1/command/{id}/status`},
		{http.MethodGet, `/api/v1/command/c1`, `/api/v1/command/{id}`},
		{http.MethodGet, `/api/v1/commands`, `/api/v1/commands`},
		{http.MethodGet, `/api/v1/cluster/statuses`, `/api/v1/cluster/statuses`},
		{http.MethodGet, `/api/v1/clusters/health`, `/api/v1/clusters/health`},
		{http.MethodGet, `/api/v1/cluster/k1/health`, `/api/v1/cluster/{id}/health`},
		{http.MethodGet, `/api/v1/cluster/k1/status`, `/api/v1/cluster/{id}/status`},
		{http.MethodPut, `/api/v1/cluster/k1/status`, `/api/v1/cluster/{id}/status`},
		{http.MethodGet, `/api/v1/cluster/k1`, `/api/v1/cluster/{id}`},
		{http.MethodGet, `/api/v1/clusters`, `/api/v1/clusters`},
	} {
		t.Run(tt.method+` `+tt.path, func(t *testing.T) {
			_, pattern := api.Handler(httptest.NewRequest(tt.method, tt.path, nil))
			if want := tt.method + ` ` + tt.route; pattern != want {
				t.Errorf("route = %q, want %q", pattern, want)
			}
		})
	}
}

// API routes match exact paths: a typo or an extra path segment is an error, never a call to the
// nearest handler (POST /jobs used to submit a job; PUT /command/x/anything reached submitCommand).
// Every API error is JSON, so none of these fall through to the web UI proxy.
func TestRoutingErrors(t *testing.T) {
	for _, tt := range []struct {
		method, path string
		want         int // 0: any error status
	}{
		{http.MethodGet, `/api/v1/no-such-endpoint`, http.StatusNotFound},
		{http.MethodGet, `/api/v1/jobsXYZ`, http.StatusNotFound},
		{http.MethodGet, `/api/v1/clusters/`, http.StatusNotFound},
		{http.MethodGet, `/api/v1/job/j1/stdout/extra`, http.StatusNotFound},
		{http.MethodPut, `/api/v1/command/c1/anything`, http.StatusNotFound},
		{http.MethodPost, `/api/v1/jobs`, http.StatusMethodNotAllowed},
		{http.MethodDelete, `/api/v1/job/j1`, http.StatusMethodNotAllowed},
		{http.MethodGet, `/api/v1/job/some-id/passwd`, 0}, // file not in the stdout/stderr/result allowlist
	} {
		t.Run(tt.method+` `+tt.path, func(t *testing.T) {
			h := newTestHeimdall(t, testSetup{identity: fakeIdentity{user: testUser}})
			rec := serve(t, h, tt.method, tt.path, ``)
			apiError(t, rec)
			switch {
			case tt.want != 0 && rec.Code != tt.want:
				t.Errorf("status %d, want %d", rec.Code, tt.want)
			case rec.Code < 400:
				t.Errorf("status %d, want an error", rec.Code)
			}
		})
	}
}

// A known API path called with the wrong method returns 405 with an Allow header (RFC 9110 15.5.6):
// it tells a client the path is right and which methods it takes, where 404 sent them hunting for
// a typo. gorilla/mux 1.8.1 subrouters dropped the method mismatch, so this used to be 404. ServeMux
// serves HEAD for every GET route, so Allow lists it too.
func TestWrongMethodReturns405(t *testing.T) {
	h := newTestHeimdall(t, testSetup{identity: fakeIdentity{user: testUser}})
	for _, tt := range []struct{ method, path, allow string }{
		{http.MethodPost, `/api/v1/jobs`, `GET, HEAD`},
		{http.MethodDelete, `/api/v1/command/` + testCommandID + `/status`, `GET, HEAD, PUT`},
		{http.MethodPost, `/api/v1/job/j1`, `GET, HEAD`},
		{http.MethodPut, `/api/v1/job`, `POST`},
		// the definition endpoints are gone: commands and clusters are defined in config
		{http.MethodPut, `/api/v1/command/` + testCommandID, `GET, HEAD`},
		{http.MethodPut, `/api/v1/cluster/` + testClusterID, `GET, HEAD`},
	} {
		rec := serve(t, h, tt.method, tt.path, ``)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s %s: status %d, want 405", tt.method, tt.path, rec.Code)
		}
		if allow := rec.Header().Get(`Allow`); allow != tt.allow {
			t.Errorf("%s %s: Allow %q, want %q", tt.method, tt.path, allow, tt.allow)
		}
		apiError(t, rec)
	}
}

// When the identity plugin rejects a request's credentials, the request gets 401 on every route, reads
// and the web UI included. The middleware used to drop the error and carry on as anonymous, so a
// rejected token still read everything. The plugin's error text must not reach the client.
func TestIdentityPluginErrorRejected(t *testing.T) {
	const pluginErr = `token expired`

	for _, tt := range []struct{ name, method, path, body string }{
		{name: `API read`, method: http.MethodGet, path: `/api/v1/clusters/health`},
		{name: `API write`, method: http.MethodPost, path: `/api/v1/job`, body: testJobBody},
		{name: `unknown API endpoint`, method: http.MethodGet, path: `/api/v1/no-such-endpoint`},
		{name: `web UI`, method: http.MethodGet, path: `/`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newTestHeimdall(t, testSetup{identity: fakeIdentity{err: errors.New(pluginErr)}})
			rec := serve(t, h, tt.method, tt.path, tt.body)
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("%s %s: status %d, want 401; body: %s", tt.method, tt.path, rec.Code, rec.Body)
			}
			if msg := apiError(t, rec); strings.Contains(msg, pluginErr) {
				t.Errorf("error %q leaks the plugin's error", msg)
			}
		})
	}
}

// A request body that isn't valid JSON returns 400. It used to return 500: a malformed body is the
// client's mistake, and as a 500 it tripped server-error alerts and told the client to retry
// something that can never work.
func TestMalformedBodyReturns400(t *testing.T) {
	h := newTestHeimdall(t, testSetup{identity: fakeIdentity{user: testUser}})
	if rec := serve(t, h, http.MethodPost, `/api/v1/job`, `{"name":`); rec.Code != http.StatusBadRequest {
		t.Errorf("POST with a malformed body: status %d, want 400; body: %s", rec.Code, rec.Body)
	}
}

// Routing tags are mandatory: a command needs tags and cluster_tags, a cluster needs tags, and a job
// needs command_criteria and cluster_criteria. A request without one, or with an empty list, gets
// 400 before anything is stored. Routing must be intentional: anyone who wants "any cluster" gives
// every cluster the same tag.
//
// Before this check, an empty list made resolveJob match anything (every set contains the empty
// set), then failed to store with a SQL syntax error (500; a sync job ran and was never recorded),
// and a missing list panicked on PUT /command and PUT /cluster. The DAL's `len(tagItems) > 0`
// guard is always true (its args hold the row id), but it can no longer see an empty set.
func TestMissingRoutingTagsReturn400(t *testing.T) {

	// matches the harness's command and cluster, so only the missing field stops it
	jobBody := func() map[string]any {
		return map[string]any{`name`: `j`, `version`: `1`, `command_criteria`: []string{`type:test`}, `cluster_criteria`: []string{`type:local`}}
	}

	tests := []struct {
		method, path string
		body         func() map[string]any
		field        string
	}{
		{http.MethodPost, `/api/v1/job`, jobBody, `command_criteria`},
		{http.MethodPost, `/api/v1/job`, jobBody, `cluster_criteria`},
	}
	for _, tt := range tests {
		for _, missing := range []string{`missing`, `empty`} {
			t.Run(tt.method+` `+tt.path+` `+missing+` `+tt.field, func(t *testing.T) {
				body := tt.body()
				if missing == `missing` {
					delete(body, tt.field)
				} else {
					body[tt.field] = []string{}
				}
				data, err := json.Marshal(body)
				if err != nil {
					t.Fatal(err)
				}

				h := newTestHeimdall(t, testSetup{identity: fakeIdentity{user: testUser}})
				if rec := serve(t, h, tt.method, tt.path, string(data)); rec.Code != http.StatusBadRequest {
					t.Errorf("status %d, want 400; body: %s", rec.Code, rec.Body)
				}
			})
		}
	}
}

// API request bodies are capped at server.max_request_bytes: one client used to be able to make
// the server buffer as much as it could send. At the cap a request behaves like any other; one
// byte over gets 413 before the handler sees it.
func TestRequestBodyLimited(t *testing.T) {
	// submitBody is a valid job request of exactly n bytes whose criteria match no command,
	// so it is rejected before the (nil) database either way.
	submitBody := func(n int) string {
		prefix, suffix := `{"name":"j","command_criteria":["type:nope"],"description":"`, `"}`
		return prefix + strings.Repeat(`x`, n-len(prefix)-len(suffix)) + suffix
	}

	tests := []struct {
		name     string
		limit    int64 // server.max_request_bytes; 0 means unset
		size     int
		tooLarge bool
	}{
		{name: `at the configured cap`, limit: 1024, size: 1024},
		{name: `over the configured cap`, limit: 1024, size: 1025, tooLarge: true},
		{name: `at the default cap`, size: defaultMaxRequestBytes},
		{name: `over the default cap`, size: defaultMaxRequestBytes + 1, tooLarge: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newTestHeimdall(t, testSetup{identity: fakeIdentity{user: testUser}})
			h.Server.MaxRequestBytes = tt.limit
			baseline := serve(t, h, http.MethodPost, `/api/v1/job`, submitBody(200))

			rec := serve(t, h, http.MethodPost, `/api/v1/job`, submitBody(tt.size))
			switch {
			case tt.tooLarge && rec.Code != http.StatusRequestEntityTooLarge:
				t.Errorf("%d-byte body: status %d, want 413", tt.size, rec.Code)
			case tt.tooLarge && apiError(t, rec) == ``:
				t.Errorf("%d-byte body: 413 without a JSON error; body: %s", tt.size, rec.Body)
			case !tt.tooLarge && rec.Code != baseline.Code:
				t.Errorf("%d-byte body: status %d, want %d like a small body", tt.size, rec.Code, baseline.Code)
			}
		})
	}
}

// WHAT: payload_handler latency is recorded once per request, measuring that request. In
// handler.go payloadHandler, the timer moves inside the returned handler:
//
//	return func(w http.ResponseWriter, r *http.Request) {
//		defer payloadHandlerMethod.RecordLatency(time.Now()) // today: one level up, at construction
//		...
//
// This lands with the planned move to github.com/babourine/x/pkg/telemetry: create the Method
// once, call `defer m.Latency(time.Now())` inside the closure. That migration also replaces
// observedLatencies (which parses hladush/go-telemetry's console output) with a /metrics scrape:
// the ..._duration_microseconds histogram count +1 per request, sum >= 50000.
//
// WHY: the defer runs when payloadHandler(...) is called, which is while the router is built.
// Every route records one ~0ms observation at startup and nothing per request, so the
// payload_handler latency metric has never measured a request: dashboards and latency alerts
// built on it see a flat line however slow the API gets.
func TestWantPayloadLatencyPerRequest(t *testing.T) {
	t.Skip("want: payload_handler latency measures each request")
	if emitter := os.Getenv(`METRICS_EMITTER`); emitter != `` && emitter != `console` {
		t.Skipf("METRICS_EMITTER=%s: latency observations aren't on stdout", emitter)
	}

	h := newTestHeimdall(t, testSetup{handler: fakeChecker{delay: 50 * time.Millisecond}, healthCheck: true})
	router := h.router() // build outside the capture: construction-time observations don't count

	out := captureStdout(t, func() {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, `/api/v1/cluster/`+testClusterID+`/health`, nil))
		if rec.Code != http.StatusOK {
			t.Errorf("health: status %d; body: %s", rec.Code, rec.Body)
		}
	})

	got := observedLatencies(t, out, `payload_handler_latency`)
	if len(got) != 1 || got[0] < 50 {
		t.Errorf("payload_handler latency observations for one 50ms request = %v (ms), want exactly one >= 50", got)
	}
}

// A job whose criteria match no active command and cluster is a 400: the request can't be routed
// as written, and the message says so. It used to be a 500.
func TestUnroutableJobReturns400(t *testing.T) {
	for _, tt := range []struct{ name, command, cluster string }{
		{`no matching command`, `type:nope`, `type:local`},
		{`no matching cluster`, `type:test`, `type:nope`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newTestHeimdall(t, testSetup{identity: fakeIdentity{user: testUser}})
			body := `{"name":"j","version":"1","command_criteria":["` + tt.command + `"],"cluster_criteria":["` + tt.cluster + `"]}`
			rec := serve(t, h, http.MethodPost, `/api/v1/job`, body)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("status %d, want 400; body: %s", rec.Code, rec.Body)
			}
			if msg := apiError(t, rec); !strings.Contains(msg, `command-cluster pair is not found`) {
				t.Errorf("error %q, want it to say no command-cluster pair matched", msg)
			}
		})
	}
}

// Commands and clusters are defined only in config, so the API has no endpoint to define one:
// PUT /command/{id} and PUT /cluster/{id} are gone. A command registered through the API used to
// be listed but could never run (routing reads the config, and no plugin handler is built for it),
// and a restart overwrote any API change to a config-defined one. PUT .../status stays: status is
// runtime state the database owns. The paths still have GET routes, so a PUT gets 405.
func TestCatalogDefinitionsAreConfigOnly(t *testing.T) {
	h := newTestHeimdall(t, testSetup{identity: fakeIdentity{user: testUser}})

	body := `{"name":"x","version":"1","plugin":"ping","tags":["type:x"],"cluster_tags":["type:x"]}`
	for _, path := range []string{`/api/v1/command/` + testCommandID, `/api/v1/cluster/` + testClusterID} {
		t.Run(path, func(t *testing.T) {
			rec := serve(t, h, http.MethodPut, path, body)
			if rec.Code != http.StatusMethodNotAllowed {
				t.Errorf("status %d, want 405; body: %s", rec.Code, rec.Body)
			}
			apiError(t, rec)
		})
	}
}

// An API path must use the default percent-encoding. ServeMux matches the decoded path, so
// PUT /api/v1/%63ommand/x/status reached the status handler while a proxy rule written for
// /api/v1/command/*/status never saw it. Paths that need encoding (a space in an id) still work.
func TestOverEncodedAPIPathRefused(t *testing.T) {
	h := newTestHeimdall(t, testSetup{identity: fakeIdentity{user: testUser}})

	for _, tt := range []struct {
		method, path string
		want         int
	}{
		{http.MethodPut, `/api/v1/%63ommand/` + testCommandID + `/status`, http.StatusBadRequest},
		{http.MethodGet, `/api/v1/%63lusters`, http.StatusBadRequest},
		{http.MethodGet, `/%61pi/v1/clusters`, http.StatusBadRequest},
		{http.MethodGet, `/api/v1/cluster/a%2Fb`, http.StatusBadRequest},
		{http.MethodGet, `/api/v1/cluster/` + testClusterID + `%2Fhealth`, http.StatusBadRequest},
		// needed encoding: the default form, served as usual
		{http.MethodGet, `/api/v1/cluster/no%20such/health`, http.StatusNotFound},
	} {
		t.Run(tt.method+` `+tt.path, func(t *testing.T) {
			rec := serve(t, h, tt.method, tt.path, `{"status":"inactive"}`)
			if rec.Code != tt.want {
				t.Errorf("status %d, want %d; body: %s", rec.Code, tt.want, rec.Body)
			}
			apiError(t, rec)
		})
	}
}
