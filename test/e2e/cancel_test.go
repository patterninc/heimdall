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

// Cancelling a job that already finished returns 409 Conflict, and an unknown job 404. Both used to
// return 500, so a routine race ("too late, it finished") looked like a server error.
func TestCancelFinishedJobConflicts(t *testing.T) {
	c := newClient(t)

	submitted := c.submitPing(t)
	c.waitForJob(t, submitted.ID)

	status, data := c.do(t, http.MethodPost, `/job/`+submitted.ID+`/cancel`, nil)
	if status != http.StatusConflict {
		t.Errorf("cancel of a finished job: status %d, want 409; body: %s", status, data)
	}

	c.mustDo(t, http.MethodPost, `/job/00000000-0000-0000-0000-000000000000/cancel`, nil, http.StatusNotFound)
}

// Only a job's owner or an admin can cancel it: another user gets 403 and the job keeps running;
// an admin, named by user or by group, can cancel anyone's job.
func TestCancelOnlyByOwnerOrAdmin(t *testing.T) {
	c := newClient(t)

	tests := []struct {
		name   string
		caller *client
		want   int
	}{
		{`another user`, c.as(`someone-else@heimdall`), http.StatusForbidden},
		{`another user in another group`, c.as(`someone-else@heimdall`).inGroups(`data`), http.StatusForbidden},
		{`admin by user`, c.as(adminUser), http.StatusOK},
		{`admin by group`, c.as(`oncall@heimdall`).inGroups(`data`, adminGroup), http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			submitted := c.submitJob(t, shellJob(uniqueName(t), `sleep`, `300`))
			c.waitForStatus(t, submitted.ID, `RUNNING`, jobTimeout)
			// stop the sleep whichever way the assertion goes
			t.Cleanup(func() { c.do(t, http.MethodPost, `/job/`+submitted.ID+`/cancel`, nil) })

			status, data := tt.caller.do(t, http.MethodPost, `/job/`+submitted.ID+`/cancel`, nil)
			if status != tt.want {
				t.Fatalf("cancel: status %d, want %d; body: %s", status, tt.want, data)
			}
			j := decode[jobResponse](t, c.mustDo(t, http.MethodGet, `/job/`+submitted.ID, nil, http.StatusOK))
			if tt.want == http.StatusForbidden && j.Status != `RUNNING` {
				t.Errorf("after a refused cancel the job is %s, want RUNNING", j.Status)
			}
			if tt.want == http.StatusOK && j.CanceledBy != tt.caller.user {
				t.Errorf("canceled_by = %q, want %s", j.CanceledBy, tt.caller.user)
			}
		})
	}
}
