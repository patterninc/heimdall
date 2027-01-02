package heimdall

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/babourine/x/pkg/build"

	"github.com/patterninc/heimdall/pkg/plugin"
	"github.com/patterninc/heimdall/test/pkg/telemetrytest"
)

// `api:` entries need unique names and paths that conflict with neither a built-in route nor each
// other. `/` isn't built in: an entry may take it.
func TestValidateAPI(t *testing.T) {
	tests := []struct {
		name         string
		config       string
		wantErr      string // empty: valid
		wantWarnings []string
	}{
		{`none`, ``, ``, nil},
		{`one`, "api:\n  - {name: metrics, path: /metrics, plugin: proxy}", ``, nil},
		{`subtree under the API`, "api:\n  - {name: ext, path: /api/v1/ext/, plugin: x}", ``, nil},
		{`two`, "api:\n  - {name: a, path: /a, plugin: x}\n  - {name: b, path: /b/, plugin: x}", ``, nil},
		{`empty entry`, "api:\n  - null", `api entry is empty`, nil},
		{`no name`, "api:\n  - {path: /a, plugin: x}", `api name is required`, nil},
		{`relative path`, "api:\n  - {name: a, path: a, plugin: x}", `api path must start with /`, nil},
		{`duplicate name`, "api:\n  - {name: a, path: /a, plugin: x}\n  - {name: a, path: /b, plugin: x}", `api names are not unique`, nil},
		{`same path twice`, "api:\n  - {name: a, path: /a, plugin: x}\n  - {name: b, path: /a, plugin: x}", `api b: path /a`, nil},
		{`over a built-in route`, "api:\n  - {name: a, path: /api/v1/job/x, plugin: x}", `api a: path /api/v1/job/x`, nil},
		{`the whole API`, "api:\n  - {name: a, path: /api/v1/, plugin: x}", `api a: path /api/v1/`, nil},
		{`the root`, "api:\n  - {name: a, path: /, plugin: x}", ``, nil},
		{`the root twice`, "api:\n  - {name: a, path: /, plugin: x}\n  - {name: b, path: /, plugin: x}", `api b: path /`, nil},
		{`the whole API beside the root`, "api:\n  - {name: a, path: /, plugin: x}\n  - {name: b, path: /api/v1/, plugin: x}", `api b: path /api/v1/`, nil},
		{`a built-in route beside the root`, "api:\n  - {name: a, path: /, plugin: x}\n  - {name: b, path: /api/v1/job/x, plugin: x}", `api b: path /api/v1/job/x`, nil},
		{`pprof beside the root`, "api:\n  - {name: a, path: /, plugin: x}\n  - {name: b, path: /debug/pprof/, plugin: x}", `api b: path /debug/pprof/`, nil},
		{`a method in the path`, "api:\n  - {name: a, path: GET /a, plugin: x}", `api path must start with /`, nil},
		{`unknown key`, "api:\n  - {name: a, path: /a, plugin: x, nope: 1}", `field nope not found`, nil},
		{`exact built-in path`, "api:\n  - {name: a, path: /api/v1/jobs, plugin: x}", ``, []string{`GET /api/v1/jobs`}},
		{`wildcard built-in path`, "api:\n  - {name: a, path: '/api/v1/command/{id}/status', plugin: x}", ``, []string{`GET /api/v1/command/{id}/status`, `PUT /api/v1/command/{id}/status`}},
		{`subtree over built-in routes`, "api:\n  - {name: a, path: /api/v1/cluster/, plugin: x}", ``, []string{
			`GET /api/v1/cluster/statuses`,
			`GET /api/v1/cluster/{id}/health`,
			`GET /api/v1/cluster/{id}/status`,
			`PUT /api/v1/cluster/{id}/status`,
			`GET /api/v1/cluster/{id}`,
		}},
		{`redirect from a literal subtree`, "api:\n  - {name: a, path: /api/v1/command/c1/status/, plugin: x}", ``, []string{`GET /api/v1/command/{id}/status`, `PUT /api/v1/command/{id}/status`}},
		{`redirect from an exact trailing slash`, "api:\n  - {name: a, path: '/api/v1/command/c1/status/{$}', plugin: x}", ``, []string{`GET /api/v1/command/{id}/status`, `PUT /api/v1/command/{id}/status`}},
		{`redirect from a literal file subtree`, "api:\n  - {name: a, path: /api/v1/job/c1/stdout/, plugin: x}", ``, []string{`GET /api/v1/job/{id}/{file}`}},
		{`wildcard subtree`, "api:\n  - {name: a, path: '/api/v1/job/{id}/', plugin: x}", ``, []string{
			`GET /api/v1/job/statuses`,
			`GET /api/v1/job/{id}/status`,
			`POST /api/v1/job/{id}/cancel`,
			`GET /api/v1/job/{id}/{file}`,
			`GET /api/v1/job/{id}`,
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			logs := captureLogs(t)
			_, err := loadAndValidate(t, test.config)
			if test.wantErr == `` && err != nil {
				t.Fatalf("validate: %v", err)
			}
			if test.wantErr != `` && (err == nil || !strings.Contains(err.Error(), test.wantErr)) {
				t.Fatalf("validate: %v, want %q", err, test.wantErr)
			}
			checkWarnedRoutes(t, logs.String(), test.wantWarnings)
		})
	}
}

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logs bytes.Buffer
	original := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(original) })
	return &logs
}

func checkWarnedRoutes(t *testing.T, logs string, wantRoutes []string) {
	t.Helper()
	if count := strings.Count(logs, `level=WARN`); count != len(wantRoutes) {
		t.Errorf("%d warnings, want %d:\n%s", count, len(wantRoutes), logs)
	}
	if strings.Contains(logs, `api=""`) {
		t.Errorf("a warning names no entry:\n%s", logs)
	}
	for _, route := range wantRoutes {
		if !strings.Contains(logs, `route="`+route+`"`) {
			t.Errorf("log has no warning for %s:\n%s", route, logs)
		}
	}
}

// fakeExtension echoes what heimdall told it about the caller. /ext/fail answers 500; a body is
// read whole, so the request body limit shows.
type fakeExtension struct{}

func (fakeExtension) Handler(host plugin.Host) (http.Handler, error) {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.ReadAll(r.Body); err != nil {
			http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
			return
		}
		if r.URL.Path == `/ext/fail` {
			http.Error(w, `failed`, http.StatusInternalServerError)
			return
		}
		caller := host.Caller(r)
		fmt.Fprintf(w, "%s admin=%v", caller.User, host.IsAdmin(caller))
	}), nil
}

type failingExtension struct{}

func (failingExtension) Handler(plugin.Host) (http.Handler, error) {
	return nil, errors.New(`no database`)
}

// newExtensionHeimdall is a test server with the fake api plugin mounted at /ext/.
func newExtensionHeimdall(t *testing.T, identity plugin.Identifier) *Heimdall {
	t.Helper()
	h := newTestHeimdall(t, testSetup{identity: identity})
	h.Build = &build.Build{Version: testVersion}
	h.API = []*plugin.API{{Name: `ext`, Path: `/ext/`, Extension: fakeExtension{}}}
	if err := h.buildExtensions(); err != nil {
		t.Fatal(err)
	}
	return h
}

// An api plugin's routes get heimdall's rules, which it can't opt out of: the identity plugin
// identifies the caller, anonymous callers may only read, over-encoded paths and oversized bodies
// are refused. The plugin sees the caller and whether they're an admin; built-in routes are
// unaffected.
func TestExtensionRules(t *testing.T) {

	tests := []struct {
		name       string
		identity   plugin.Identifier
		method     string
		path       string
		body       string
		wantStatus int
		wantBody   string // a substring
	}{
		{`anonymous read`, nil, http.MethodGet, `/ext/x`, ``, http.StatusOK, ` admin=false`},
		{`identified read`, fakeIdentity{user: testUser}, http.MethodGet, `/ext/x`, ``, http.StatusOK, testUser + ` admin=true`},
		{`anonymous write`, nil, http.MethodPost, `/ext/x`, `{}`, http.StatusUnauthorized, `cannot identify caller`},
		{`identified write`, fakeIdentity{user: testUser}, http.MethodPost, `/ext/x`, `{}`, http.StatusOK, testUser},
		{`rejected credentials`, fakeIdentity{err: errors.New(`bad token`)}, http.MethodGet, `/ext/x`, ``, http.StatusUnauthorized, `cannot identify caller`},
		{`over-encoded path`, nil, http.MethodGet, `/ext/%78`, ``, http.StatusBadRequest, `percent-encoded`},
		{`oversized body`, fakeIdentity{user: testUser}, http.MethodPost, `/ext/x`, strings.Repeat(`x`, defaultMaxRequestBytes+1), http.StatusRequestEntityTooLarge, ``},
		{`built-in route`, nil, http.MethodGet, `/api/v1/nope`, ``, http.StatusNotFound, `unknown endpoint`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := serve(t, newExtensionHeimdall(t, tt.identity), tt.method, tt.path, tt.body)
			if rec.Code != tt.wantStatus || !strings.Contains(rec.Body.String(), tt.wantBody) {
				t.Errorf("%s %s = %d %q, want %d with %q", tt.method, tt.path, rec.Code, rec.Body.String(), tt.wantStatus, tt.wantBody)
			}
		})
	}

}

// Each api entry is measured on its own: latency, and responses by status, 5xx as errors.
func TestExtensionMetrics(t *testing.T) {

	telemetrytest.Start(t)

	const (
		success  = `heimdall_api_extension_counter_success_total`
		errs     = `heimdall_api_extension_counter_errors_total`
		duration = `heimdall_api_extension_duration_microseconds_count`
	)
	ok := []string{`name`, `ext`, `tag`, `200`}
	failed := []string{`name`, `ext`, `error`, `500`}
	okBefore, failedBefore := telemetrytest.Value(t, success, ok...), telemetrytest.Value(t, errs, failed...)
	durationBefore := telemetrytest.Value(t, duration, `name`, `ext`)

	h := newExtensionHeimdall(t, nil)
	serve(t, h, http.MethodGet, `/ext/x`, ``)
	serve(t, h, http.MethodGet, `/ext/fail`, ``)

	if got := telemetrytest.Value(t, success, ok...) - okBefore; got != 1 {
		t.Errorf("200s went up by %v, want 1", got)
	}
	if got := telemetrytest.Value(t, errs, failed...) - failedBefore; got != 1 {
		t.Errorf("500s went up by %v, want 1", got)
	}
	if got := telemetrytest.Value(t, duration, `name`, `ext`) - durationBefore; got != 2 {
		t.Errorf("latencies recorded went up by %v, want 2", got)
	}

}

const testVersion = `1.2.3`

// headersExtension echoes the caller headers it received, one per line.
type headersExtension struct{}

func (headersExtension) Handler(plugin.Host) (http.Handler, error) {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, name := range []string{`X-Heimdall-User`, `X-Heimdall-Groups`, `X-Heimdall-Version`} {
			fmt.Fprintf(w, "%s=%q\n", name, r.Header.Values(name))
		}
	}), nil
}

// Every api plugin gets the caller headers from heimdall, never from the client: the identified
// user, their groups (sorted, comma-separated, each percent-encoded) and heimdall's version. An
// anonymous caller gets no user or groups, whatever it sent.
func TestExtensionCallerHeaders(t *testing.T) {

	spoofed := http.Header{
		`X-Heimdall-User`:    {`mallory`},
		`X-Heimdall-Groups`:  {`admins`},
		`X-Heimdall-Version`: {`9.9.9`},
	}
	tests := []struct {
		name     string
		identity plugin.Identifier
		sent     http.Header
		want     string
	}{
		{`anonymous`, nil, nil, "X-Heimdall-User=[]\nX-Heimdall-Groups=[]\nX-Heimdall-Version=[\"1.2.3\"]\n"},
		{`anonymous spoofing`, nil, spoofed, "X-Heimdall-User=[]\nX-Heimdall-Groups=[]\nX-Heimdall-Version=[\"1.2.3\"]\n"},
		{`user without groups`, fakeIdentity{user: testUser}, spoofed, "X-Heimdall-User=[\"alice@heimdall\"]\nX-Heimdall-Groups=[]\nX-Heimdall-Version=[\"1.2.3\"]\n"},
		{`user with groups`, fakeIdentity{user: testUser, groups: []string{`ops`, `cn=dev,ou=eng`, `data team`}}, spoofed, "X-Heimdall-User=[\"alice@heimdall\"]\nX-Heimdall-Groups=[\"cn=dev%2Cou=eng,data%20team,ops\"]\nX-Heimdall-Version=[\"1.2.3\"]\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newTestHeimdall(t, testSetup{identity: tt.identity})
			h.Build = &build.Build{Version: testVersion}
			h.API = []*plugin.API{{Name: `headers`, Path: `/headers`, Extension: headersExtension{}}}
			if err := h.buildExtensions(); err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodGet, `/headers`, nil)
			for name, values := range tt.sent {
				req.Header[name] = values
			}
			rec := httptest.NewRecorder()
			h.router().ServeHTTP(rec, req)
			if rec.Code != http.StatusOK || rec.Body.String() != tt.want {
				t.Errorf("= %d\n%s\nwant 200\n%s", rec.Code, rec.Body, tt.want)
			}
		})
	}

}

// An api entry at `/` gets every request no other route takes, with the same rules as any other
// entry; the API keeps its own paths. Heimdall serves nothing at `/` itself: without an entry
// there, such a request gets 404.
func TestDefaultRoute(t *testing.T) {

	tests := []struct {
		name       string
		root       bool // an api entry at /
		method     string
		path       string
		wantStatus int
		wantBody   string // a substring
	}{
		{`no entry at the root`, false, http.MethodGet, `/`, http.StatusNotFound, ``},
		{`no entry, deep`, false, http.MethodGet, `/some/deep/path`, http.StatusNotFound, ``},
		{`entry at the root`, true, http.MethodGet, `/`, http.StatusOK, ` admin=false`},
		{`entry deep`, true, http.MethodGet, `/some/deep/path`, http.StatusOK, ` admin=false`},
		{`entry keeps the rules`, true, http.MethodPost, `/x`, http.StatusUnauthorized, `cannot identify caller`},
		{`API still the API`, true, http.MethodGet, `/api/v1/nope`, http.StatusNotFound, `unknown endpoint`},
		{`API method still the API`, true, http.MethodPost, `/api/v1/jobs`, http.StatusMethodNotAllowed, `method not allowed`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newTestHeimdall(t, testSetup{})
			h.Build = &build.Build{Version: testVersion}
			if tt.root {
				h.API = []*plugin.API{{Name: `root`, Path: `/`, Extension: fakeExtension{}}}
				if err := h.buildExtensions(); err != nil {
					t.Fatal(err)
				}
			}
			rec := serve(t, h, tt.method, tt.path, ``)
			if rec.Code != tt.wantStatus || !strings.Contains(rec.Body.String(), tt.wantBody) {
				t.Errorf("%s %s = %d %q, want %d with %q", tt.method, tt.path, rec.Code, rec.Body.String(), tt.wantStatus, tt.wantBody)
			}
		})
	}

}

// A plugin that can't build its handler stops startup, naming its entry.
func TestBuildExtensionsFails(t *testing.T) {

	h := &Heimdall{API: []*plugin.API{{Name: `health`, Path: `/health`, Extension: failingExtension{}}}}
	if err := h.buildExtensions(); err == nil || err.Error() != `api health: no database` {
		t.Errorf("buildExtensions: %v, want %q", err, `api health: no database`)
	}

}
