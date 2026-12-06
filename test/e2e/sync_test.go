package e2e

import (
	"testing"
)

// TestSyncJob checks that a sync command runs inside the submit request and returns the finished job.
func TestSyncJob(t *testing.T) {
	c := newClient(t)

	done := c.submitJob(t, shellJob(uniqueName(t), `echo-sync`, `hello`))
	if done.Status != `SUCCEEDED` {
		t.Fatalf("sync submit returned status %s (%s), want SUCCEEDED", done.Status, done.Error)
	}

	// the sync path records the job in the background, so give the insert a moment
	data := c.getWithRetry(t, `/job/`+done.ID)
	if j := decode[jobResponse](t, data); j.Status != `SUCCEEDED` || j.User != testUser {
		t.Errorf("GET /job/%s = %+v, want status SUCCEEDED, user %s", done.ID, j, testUser)
	}
}
