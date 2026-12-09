package e2e

import (
	"net/http"
	"testing"
	"time"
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

// TestDrainedClusterGetsNoJobs: a cluster drained through the API gets no new jobs once the change
// reaches routing (a status cache refresh), and gets them again once it's reactivated.
func TestDrainedClusterGetsNoJobs(t *testing.T) {
	c := newClient(t)

	setStatus := func(s string) {
		c.mustDo(t, http.MethodPut, `/cluster/`+drainClusterID+`/status`, map[string]any{`status`: s}, http.StatusOK)
	}
	t.Cleanup(func() { setStatus(`active`) })

	job := map[string]any{
		`name`:             uniqueName(t),
		`version`:          `0.0.1`,
		`command_criteria`: []string{`type:ping-drain`},
		`cluster_criteria`: []string{`type:drain`},
	}
	// submitUntil submits the job until it gets want, allowing the status cache one refresh
	submitUntil := func(want int) {
		t.Helper()
		deadline := time.Now().Add(statusCacheWait)
		for {
			status, data := c.do(t, http.MethodPost, `/job`, job)
			if status == want {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("submit: status %d, want %d; body: %s", status, want, data)
			}
			time.Sleep(pollInterval)
		}
	}

	setStatus(`inactive`)
	submitUntil(http.StatusBadRequest)

	setStatus(`active`)
	submitUntil(http.StatusOK)
}
