package e2e

import (
	"net/http"
	"testing"
)

// TestCatalogStatus changes the status of a command and a cluster defined in config, reads it back,
// and sets it back. Status is runtime state the database owns; definitions come only from config.
// The drain fixtures run nothing other tests need.
func TestCatalogStatus(t *testing.T) {
	c := newClient(t)

	for _, path := range []string{`/command/` + drainCommandID, `/cluster/` + drainClusterID} {
		t.Run(pathName(path), func(t *testing.T) {
			setStatus := func(s string) objectResponse {
				return decode[objectResponse](t, c.mustDo(t, http.MethodPut, path+`/status`, map[string]any{`status`: s}, http.StatusOK))
			}
			t.Cleanup(func() { setStatus(`active`) })

			if got := setStatus(`inactive`); got.Status != `INACTIVE` {
				t.Errorf("PUT %s/status returned status %s, want INACTIVE", path, got.Status)
			}
			after := decode[objectResponse](t, c.mustDo(t, http.MethodGet, path+`/status`, nil, http.StatusOK))
			if after.Status != `INACTIVE` {
				t.Errorf("GET %s/status = %s after deactivating, want INACTIVE", path, after.Status)
			}
		})
	}
}

// TestCatalogDefinitionsAreConfigOnly: the API can't define a command or a cluster.
func TestCatalogDefinitionsAreConfigOnly(t *testing.T) {
	c := newClient(t)

	body := map[string]any{`name`: `e2e-api`, `version`: `1`, `status`: `active`, `plugin`: `ping`,
		`tags`: []string{`type:e2e-none`}, `cluster_tags`: []string{`type:e2e-none`}}
	for _, path := range []string{`/command/` + drainCommandID, `/cluster/` + drainClusterID} {
		t.Run(pathName(path), func(t *testing.T) {
			c.mustDo(t, http.MethodPut, path, body, http.StatusNotFound)
		})
	}
}

// TestSetStatusWithoutCaller checks that changing a status needs a caller.
func TestSetStatusWithoutCaller(t *testing.T) {
	c := newClient(t).as(``)

	for _, path := range []string{`/command/` + drainCommandID, `/cluster/` + drainClusterID} {
		t.Run(pathName(path), func(t *testing.T) {
			c.mustDo(t, http.MethodPut, path+`/status`, map[string]any{`status`: `inactive`}, http.StatusUnauthorized)
		})
	}
}
