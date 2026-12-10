package heimdall

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/patterninc/heimdall/pkg/plugin"
	"github.com/patterninc/heimdall/test/pkg/telemetrytest"
)

// `api:` entries need unique names and paths that conflict with neither a built-in route nor each
// other. A path the server would route elsewhere first (the web UI's catch-all) is allowed.
func TestValidateAPI(t *testing.T) {

	tests := []struct {
		name    string
		config  string
		wantErr string // empty: valid
	}{
		{`none`, ``, ``},
		{`one`, "api:\n  - {name: metrics, path: /metrics, plugin: proxy}", ``},
		{`subtree under the API`, "api:\n  - {name: ext, path: /api/v1/ext/, plugin: x}", ``},
		{`two`, "api:\n  - {name: a, path: /a, plugin: x}\n  - {name: b, path: /b/, plugin: x}", ``},
		{`empty entry`, "api:\n  - null", `api entry is empty`},
		{`no name`, "api:\n  - {path: /a, plugin: x}", `api name is required`},
		{`relative path`, "api:\n  - {name: a, path: a, plugin: x}", `api path must start with /`},
		{`duplicate name`, "api:\n  - {name: a, path: /a, plugin: x}\n  - {name: a, path: /b, plugin: x}", `api names are not unique`},
		{`same path twice`, "api:\n  - {name: a, path: /a, plugin: x}\n  - {name: b, path: /a, plugin: x}", `api b: path /a`},
		{`over a built-in route`, "api:\n  - {name: a, path: /api/v1/job/x, plugin: x}", `api a: path /api/v1/job/x`},
		{`the whole API`, "api:\n  - {name: a, path: /api/v1/, plugin: x}", `api a: path /api/v1/`},
		{`the root`, "api:\n  - {name: a, path: /, plugin: x}", `api a: path /`},
		{`a method in the path`, "api:\n  - {name: a, path: GET /a, plugin: x}", `api path must start with /`},
		{`unknown key`, "api:\n  - {name: a, path: /a, plugin: x, nope: 1}", `field nope not found`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := loadAndValidate(t, tt.config)
			if tt.wantErr == `` && err != nil {
				t.Fatalf("validate: %v", err)
			}
			if tt.wantErr != `` && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("validate: %v, want %q", err, tt.wantErr)
			}
		})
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

// A plugin that can't build its handler stops startup, naming its entry.
func TestBuildExtensionsFails(t *testing.T) {

	h := &Heimdall{API: []*plugin.API{{Name: `health`, Path: `/health`, Extension: failingExtension{}}}}
	if err := h.buildExtensions(); err == nil || err.Error() != `api health: no database` {
		t.Errorf("buildExtensions: %v, want %q", err, `api health: no database`)
	}

}
