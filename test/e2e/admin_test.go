package e2e

import (
	"fmt"
	"net/http"
	"testing"
	"time"
)

// TestRegisterCommandAndCluster registers a command and a cluster through the API, reads them
// back, and deactivates them. Ids are fresh each run, and there's no DELETE endpoint, so each run
// leaves one INACTIVE command and cluster behind. Their tags match nothing, so no job routes to them.
//
// This pins the database round-trip only. Job routing and health checks read the startup config,
// not these rows; whether the API or the config is the source of truth is an open decision (Q4).
func TestRegisterCommandAndCluster(t *testing.T) {
	c := newClient(t)
	suffix := fmt.Sprint(time.Now().UnixNano())

	tests := []struct {
		name string
		path string
		body map[string]any
	}{
		{
			name: `command`,
			path: `/command/e2e-command-` + suffix,
			body: map[string]any{
				`name`:         `e2e-command`,
				`version`:      suffix,
				`status`:       `active`,
				`plugin`:       `ping`,
				`context`:      map[string]any{},
				`tags`:         []string{`type:e2e-none`},
				`cluster_tags`: []string{`type:e2e-none`},
			},
		},
		{
			name: `cluster`,
			path: `/cluster/e2e-cluster-` + suffix,
			body: map[string]any{
				`name`:    `e2e-cluster`,
				`version`: suffix,
				`status`:  `active`,
				`context`: map[string]any{},
				`tags`:    []string{`type:e2e-none`},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			put := decode[objectResponse](t, c.mustDo(t, http.MethodPut, tt.path, tt.body, http.StatusOK))
			if put.Status != `ACTIVE` || put.Version != suffix {
				t.Fatalf("PUT %s returned %+v, want status ACTIVE, version %s", tt.path, put, suffix)
			}

			got := decode[objectResponse](t, c.mustDo(t, http.MethodGet, tt.path, nil, http.StatusOK))
			if got != put {
				t.Errorf("GET %s = %+v, want what PUT returned: %+v", tt.path, got, put)
			}

			status := decode[objectResponse](t, c.mustDo(t, http.MethodPut, tt.path+`/status`, map[string]any{`status`: `inactive`}, http.StatusOK))
			if status.Status != `INACTIVE` {
				t.Errorf("PUT %s/status returned status %s, want INACTIVE", tt.path, status.Status)
			}

			after := decode[objectResponse](t, c.mustDo(t, http.MethodGet, tt.path+`/status`, nil, http.StatusOK))
			if after.Status != `INACTIVE` {
				t.Errorf("GET %s/status = %s after deactivating, want INACTIVE", tt.path, after.Status)
			}
		})
	}
}

// TestRegisterWithoutCaller checks that registering a command or cluster needs a caller.
func TestRegisterWithoutCaller(t *testing.T) {
	c := newClient(t).as(``)

	for _, path := range []string{`/command/e2e-anonymous`, `/cluster/e2e-anonymous`} {
		t.Run(pathName(path), func(t *testing.T) {
			c.mustDo(t, http.MethodPut, path, map[string]any{`name`: `e2e-anonymous`, `status`: `active`}, http.StatusUnauthorized)
		})
	}
}
