package e2e

import (
	"net/http"
	"testing"
)

// TestSyncJob checks that a sync command runs inside the submit request and returns the finished job.
func TestSyncJob(t *testing.T) {
	c := newClient(t)

	done := c.submitJob(t, shellJob(uniqueName(t), `echo-sync`, `hello`))
	if done.Status != `SUCCEEDED` {
		t.Fatalf("sync submit returned status %s (%s), want SUCCEEDED", done.Status, done.Error)
	}

	// the job is recorded before submit returns, so it can be read straight away
	data := c.mustDo(t, http.MethodGet, `/job/`+done.ID, nil, http.StatusOK)
	if j := decode[jobResponse](t, data); j.Status != `SUCCEEDED` || j.User != testUser {
		t.Errorf("GET /job/%s = %+v, want status SUCCEEDED, user %s", done.ID, j, testUser)
	}
}
