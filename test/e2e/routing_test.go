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
// handler. Unknown endpoints and wrong methods both get 404.
func TestExactRouteMatching(t *testing.T) {
	c := newClient(t)

	for _, tt := range []struct{ method, path string }{
		{http.MethodGet, `/no-such-endpoint`},
		{http.MethodPost, `/jobs`},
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
