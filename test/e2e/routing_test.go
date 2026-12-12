package e2e

import (
	"net/http"
	"testing"
)

// TestErrorsAreJSON checks that API errors come back as a JSON body with an error message.
// Status codes are pinned in TestExactRouteMatching (endpoints) and wanted in
// TestWantNotFoundReturns404 (ids and files).
func TestErrorsAreJSON(t *testing.T) {
	c := newClient(t)

	for _, path := range []string{
		`/no-such-endpoint`,
		`/job/00000000-0000-0000-0000-000000000000`,
		`/job/00000000-0000-0000-0000-000000000000/stdout`,
		`/job/00000000-0000-0000-0000-000000000000/no-such-file`,
	} {
		t.Run(pathName(path), func(t *testing.T) {
			status, data := c.do(t, http.MethodGet, path, nil)
			if status < 400 {
				t.Fatalf("GET %s: status %d, want an error; body: %s", path, status, data)
			}
			if e := decode[errorResponse](t, data); e.Error == `` {
				t.Errorf("GET %s: no error message in %s", path, data)
			}
		})
	}
}

// TestExactRouteMatching checks that API routes match exact paths. With prefix matching, POST /jobs
// reached the POST /job route and submitted a job, and extra path segments reached the nearest
// handler. A wrong method on a known path is pinned in TestWrongMethodReturns405.
func TestExactRouteMatching(t *testing.T) {
	c := newClient(t)

	for _, tt := range []struct{ method, path string }{
		{http.MethodGet, `/no-such-endpoint`},
		{http.MethodGet, `/jobs/`},
		{http.MethodGet, `/job/00000000-0000-0000-0000-000000000000/stdout/extra`},
	} {
		t.Run(tt.method+`_`+pathName(tt.path), func(t *testing.T) {
			var body any
			if tt.method == http.MethodPost {
				body = pingJob(uniqueName(t)) // a real job if the route ever matches by prefix again
			}
			c.mustDo(t, tt.method, tt.path, body, http.StatusNotFound)
		})
	}
}

// TestWrongMethodReturns405 checks that a known API path called with the wrong method returns 405
// with an Allow header listing the methods it takes, as a JSON error. It used to return 404.
func TestWrongMethodReturns405(t *testing.T) {
	c := newClient(t)

	for _, tt := range []struct{ method, path, allow string }{
		{http.MethodPost, `/jobs`, `GET, HEAD`},
		{http.MethodDelete, `/job/00000000-0000-0000-0000-000000000000`, `GET, HEAD`},
		{http.MethodPut, `/job`, `POST`},
	} {
		t.Run(tt.method+`_`+pathName(tt.path), func(t *testing.T) {
			var body any
			if tt.method == http.MethodPost {
				body = pingJob(uniqueName(t)) // a real job if POST /jobs ever reaches POST /job again
			}
			status, allow, data := c.doWithHeader(t, tt.method, tt.path, body, `Allow`)
			if status != http.StatusMethodNotAllowed {
				t.Fatalf("%s %s: status %d, want 405; body: %s", tt.method, tt.path, status, data)
			}
			if allow != tt.allow {
				t.Errorf("%s %s: Allow %q, want %q", tt.method, tt.path, allow, tt.allow)
			}
			if e := decode[errorResponse](t, data); e.Error == `` {
				t.Errorf("%s %s: no error message in %s", tt.method, tt.path, data)
			}
		})
	}
}

// Unknown job, command and cluster ids, and unknown job files, return 404. They used to return 500,
// so clients and alerting couldn't tell "that doesn't exist" from "the server is broken", and 5xx
// alerts fired on typos.
func TestNotFoundReturns404(t *testing.T) {
	c := newClient(t)

	for _, path := range []string{
		`/job/00000000-0000-0000-0000-000000000000`,
		`/job/00000000-0000-0000-0000-000000000000/stdout`,
		`/job/00000000-0000-0000-0000-000000000000/no-such-file`,
		`/command/no-such-command`,
		`/command/no-such-command/status`,
		`/cluster/no-such-cluster`,
		`/cluster/no-such-cluster/status`,
		`/cluster/no-such-cluster/health`,
	} {
		t.Run(pathName(path), func(t *testing.T) {
			c.mustDo(t, http.MethodGet, path, nil, http.StatusNotFound)
		})
	}
}

// TestOverEncodedPathRefused checks that an API path percent-encoded where it needn't be gets 400 and
// changes nothing: decoded, it would reach a handler that a proxy rule written for the plain path
// never applied to.
func TestOverEncodedPathRefused(t *testing.T) {
	c := newClient(t).as(adminUser)

	path := `/%63ommand/` + drainCommandID + `/status`
	c.mustDo(t, http.MethodPut, path, map[string]string{`status`: `inactive`}, http.StatusBadRequest)
	if got := decode[objectResponse](t, c.mustDo(t, http.MethodGet, `/command/`+drainCommandID+`/status`, nil, http.StatusOK)); got.Status != `ACTIVE` {
		t.Errorf("status %s after the refused PUT, want ACTIVE", got.Status)
	}
}
