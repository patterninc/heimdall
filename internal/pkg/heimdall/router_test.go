package heimdall

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/babourine/x/pkg/set"

	"github.com/patterninc/heimdall/internal/pkg/auth"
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

// fakeAuth stands in for the auth plugin (normally a .so).
type fakeAuth struct {
	user string
	err  error
}

func (a fakeAuth) GetUser(*http.Request) (string, error) { return a.user, a.err }

// fakeHandler is a command plugin with no health check support.
type fakeHandler struct{}

func (fakeHandler) Execute(context.Context, *plugin.Runtime, *job.Job, *cluster.Cluster) error {
	return errors.New(`fakeHandler: Execute is not used by these tests`)
}

func (fakeHandler) Cleanup(context.Context, string, *cluster.Cluster) error { return nil }

// fakeChecker is a command plugin whose health check returns err.
type fakeChecker struct {
	fakeHandler
	err error
}

func (c fakeChecker) HealthCheck(context.Context, *cluster.Cluster) error { return c.err }

// testSetup describes the one command and one cluster a test server gets.
type testSetup struct {
	auth           plugin.Auth    // nil: no auth configured
	handler        plugin.Handler // nil: fakeHandler
	healthCheck    bool           // cluster health_check
	allowedCallers []string       // command allowed_callers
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
		Commands:        command.Commands{cmd.ID: cmd},
		Clusters:        cluster.Clusters{cl.ID: cl},
		commandHandlers: map[string]plugin.Handler{cmd.ID: handler},
	}
	if s.auth != nil {
		h.Auth = &auth.Auth{Plugin: s.auth}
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
	tests := []struct {
		name   string
		auth   plugin.Auth
		method string
		path   string
		body   string
		want   int
	}{
		{
			// a 403 from the allowlist proves the plugin's user reached the handler
			name:   `plugin user reaches the handler`,
			auth:   fakeAuth{user: `mallory@heimdall`},
			method: http.MethodPost, path: `/api/v1/job`, body: testJobBody,
			want: http.StatusForbidden,
		},
		{
			name:   `write without a user`,
			auth:   fakeAuth{},
			method: http.MethodPost, path: `/api/v1/job`, body: testJobBody,
			want: http.StatusUnauthorized,
		},
		{
			name:   `write with no auth configured`,
			method: http.MethodPost, path: `/api/v1/job`, body: testJobBody,
			want: http.StatusUnauthorized,
		},
		{
			name:   `read without a user`,
			auth:   fakeAuth{},
			method: http.MethodGet, path: `/api/v1/clusters/health`,
			want: http.StatusOK,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newTestHeimdall(t, testSetup{auth: tt.auth, allowedCallers: []string{testUser}})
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
				auth:           fakeAuth{user: `mallory@heimdall`},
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

func TestRoutingErrors(t *testing.T) {
	for _, path := range []string{
		`/api/v1/no-such-endpoint`,
		`/api/v1/job/some-id/passwd`, // file not in the stdout/stderr/result allowlist
	} {
		t.Run(strings.TrimPrefix(path, `/api/v1/`), func(t *testing.T) {
			h := newTestHeimdall(t, testSetup{})
			rec := serve(t, h, http.MethodGet, path, ``)
			apiError(t, rec)
			if rec.Code < 400 {
				t.Errorf("status %d, want an error", rec.Code)
			}
		})
	}
}

// WHAT: when the auth plugin returns an error, the request is rejected with 401, reads included.
// In internal/pkg/heimdall/auth.go:
//
//	username, err := h.Auth.GetUser(r)
//	if err != nil {
//		writeAPIError(w, fmt.Errorf("%w: %w", ErrNoCaller, err), nil)
//		return
//	}
//
// WHY: today the error is dropped (`// TODO: process error here...`) and the request carries on
// as anonymous. Reads need no caller, so an expired or forged token still reads every job,
// command and cluster. Phase 3 identity: "reject requests when the auth plugin errors".
func TestWantAuthPluginErrorRejected(t *testing.T) {
	t.Skip("want: auth plugin errors reject the request")

	h := newTestHeimdall(t, testSetup{auth: fakeAuth{err: errors.New(`token expired`)}})
	if rec := serve(t, h, http.MethodGet, `/api/v1/clusters/health`, ``); rec.Code != http.StatusUnauthorized {
		t.Errorf("GET with a failing auth plugin: status %d, want 401; body: %s", rec.Code, rec.Body)
	}
}

// WHAT: a request body that isn't valid JSON returns 400. In internal/pkg/heimdall/handler.go
// payloadHandler:
//
//	if err := json.Unmarshal(data, &payload); err != nil {
//		writeAPIError(w, fmt.Errorf("%w: %w", ErrBadRequest, err), nil)
//		return
//	}
//	// statusForError: case errors.Is(err, ErrBadRequest): return http.StatusBadRequest
//
// WHY: it returns 500 today. A malformed body is the client's mistake; as a 500 it trips
// server-error alerts and tells the client to retry something that can never work.
func TestWantMalformedBodyReturns400(t *testing.T) {
	t.Skip("want: malformed JSON bodies return 400")

	h := newTestHeimdall(t, testSetup{auth: fakeAuth{user: testUser}})
	if rec := serve(t, h, http.MethodPost, `/api/v1/job`, `{"name":`); rec.Code != http.StatusBadRequest {
		t.Errorf("POST with a malformed body: status %d, want 400; body: %s", rec.Code, rec.Body)
	}
}
