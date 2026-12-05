package e2e

import (
	"net/http"
	"testing"
)

// TestErrorsAreJSON checks that API errors come back as a JSON body with an error message.
// The status codes are not pinned here: see TestWantNotFoundReturns404.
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
