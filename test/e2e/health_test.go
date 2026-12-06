package e2e

import (
	"net/http"
	"testing"
)

// healthResponse is the body of both health endpoints.
type healthResponse struct {
	Healthy bool             `json:"healthy"`
	Checks  []map[string]any `json:"checks"`
}

// TestClusterHealth checks the health endpoints for the local cluster, which has health_check on.
func TestClusterHealth(t *testing.T) {
	c := newClient(t)

	for _, path := range []string{`/clusters/health`, `/cluster/` + localhostClusterID + `/health`} {
		t.Run(pathName(path), func(t *testing.T) {
			h := decode[healthResponse](t, c.mustDo(t, http.MethodGet, path, nil, http.StatusOK))
			if !h.Healthy {
				t.Errorf("GET %s = %+v, want healthy", path, h)
			}
			for _, check := range h.Checks {
				if check[`cluster_id`] == localhostClusterID {
					return
				}
			}
			t.Errorf("GET %s = %+v, want a check for %s", path, h, localhostClusterID)
		})
	}
}
