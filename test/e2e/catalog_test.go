package e2e

import (
	"net/http"
	"testing"
)

// TestCatalog checks that the commands and clusters from the startup config are served.
func TestCatalog(t *testing.T) {
	c := newClient(t)

	tests := []struct {
		name     string
		listPath string
		getPath  string
		id       string
	}{
		{name: `command`, listPath: `/commands`, getPath: `/command/`, id: pingCommandID},
		{name: `cluster`, listPath: `/clusters`, getPath: `/cluster/`, id: localhostClusterID},
	}

	for _, tt := range tests {
		t.Run(tt.name+`/list`, func(t *testing.T) {
			// filter by id: lists return the newest 101 rows, and every TestRegisterCommandAndCluster
			// run leaves rows behind, so on a long-lived database the fixture drops off the first page
			path := tt.listPath + `?id=` + tt.id
			list := decode[listResponse[objectResponse]](t, c.mustDo(t, http.MethodGet, path, nil, http.StatusOK))
			for _, o := range list.Data {
				if o.ID == tt.id {
					return
				}
			}
			t.Errorf("GET %s: %s not in %d items", path, tt.id, len(list.Data))
		})

		t.Run(tt.name+`/get`, func(t *testing.T) {
			o := decode[objectResponse](t, c.mustDo(t, http.MethodGet, tt.getPath+tt.id, nil, http.StatusOK))
			if o.ID != tt.id || o.Version != `0.0.1` || o.Status != `ACTIVE` {
				t.Errorf("GET %s%s = %+v, want id %s, version 0.0.1, status ACTIVE", tt.getPath, tt.id, o, tt.id)
			}
		})

		t.Run(tt.name+`/anonymous read`, func(t *testing.T) {
			// reads don't need a caller today; Phase 3 identity work will revisit this
			c.as(``).mustDo(t, http.MethodGet, tt.getPath+tt.id, nil, http.StatusOK)
		})
	}
}

// TestStatuses checks that the status vocabularies the UI filters on are served.
func TestStatuses(t *testing.T) {
	c := newClient(t)

	for _, path := range []string{`/job/statuses`, `/command/statuses`, `/cluster/statuses`} {
		t.Run(pathName(path), func(t *testing.T) {
			statuses := decode[[]any](t, c.mustDo(t, http.MethodGet, path, nil, http.StatusOK))
			if len(statuses) == 0 {
				t.Errorf("GET %s returned no statuses", path)
			}
		})
	}
}
