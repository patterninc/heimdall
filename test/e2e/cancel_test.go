package e2e

import (
	"net/http"
	"testing"
	"time"
)

// cancelTimeout covers the cancel path end to end: the job's cancel monitor polls every 10s,
// then the janitor moves CANCELING to CANCELED on its next pass (up to 60s apart).
const cancelTimeout = 120 * time.Second

// TestCancelRunningJob cancels a running async job and waits for it to end CANCELED.
func TestCancelRunningJob(t *testing.T) {
	c := newClient(t)

	submitted := c.submitJob(t, shellJob(uniqueName(t), `sleep`, `300`))
	c.waitForStatus(t, submitted.ID, `RUNNING`, jobTimeout)

	canceling := decode[jobResponse](t, c.mustDo(t, http.MethodPost, `/job/`+submitted.ID+`/cancel`, nil, http.StatusOK))
	if canceling.Status != `CANCELING` {
		t.Fatalf("cancel returned status %s, want CANCELING", canceling.Status)
	}

	c.waitForStatus(t, submitted.ID, `CANCELED`, cancelTimeout)

	j := decode[jobResponse](t, c.mustDo(t, http.MethodGet, `/job/`+submitted.ID, nil, http.StatusOK))
	if j.CanceledBy != testUser {
		t.Errorf("job %s canceled_by = %q, want %s", submitted.ID, j.CanceledBy, testUser)
	}
}

// TestCancelWithoutCaller checks that cancel, a write, needs a caller.
func TestCancelWithoutCaller(t *testing.T) {
	c := newClient(t)

	submitted := c.submitPing(t)
	c.as(``).mustDo(t, http.MethodPost, `/job/`+submitted.ID+`/cancel`, nil, http.StatusUnauthorized)
}
