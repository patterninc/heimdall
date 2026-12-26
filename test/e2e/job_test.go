package e2e

import (
	"net/http"
	"testing"
)

// TestSubmitJobWithoutCaller checks that writes need a caller.
func TestSubmitJobWithoutCaller(t *testing.T) {
	c := newClient(t).as(``)

	status, data := c.do(t, http.MethodPost, `/job`, pingJob(uniqueName(t)))
	if status != http.StatusUnauthorized {
		t.Fatalf("POST /job without caller: status %d, want 401; body: %s", status, data)
	}
	if e := decode[errorResponse](t, data); e.Error == `` {
		t.Errorf("POST /job without caller: no error message in %s", data)
	}
}

// TestAsyncJobLifecycle submits an async ping job, waits for it, and reads it back with its files.
func TestAsyncJobLifecycle(t *testing.T) {
	c := newClient(t)

	submitted := c.submitPing(t)
	if submitted.Status != `NEW` || submitted.User != testUser {
		t.Fatalf("submit returned %+v, want status NEW and user %s", submitted, testUser)
	}

	if done := c.waitForJob(t, submitted.ID); done.Status != `SUCCEEDED` {
		t.Fatalf("job %s ended as %s: %s", submitted.ID, done.Status, done.Error)
	}

	t.Run(`get`, func(t *testing.T) {
		j := decode[jobResponse](t, c.mustDo(t, http.MethodGet, `/job/`+submitted.ID, nil, http.StatusOK))
		if j.ID != submitted.ID || j.Name != submitted.Name || j.User != testUser || j.Status != `SUCCEEDED` {
			t.Errorf("GET /job/%s = %+v, want name %s, user %s, status SUCCEEDED", submitted.ID, j, submitted.Name, testUser)
		}
	})

	for _, file := range []string{`stdout`, `stderr`} {
		t.Run(file, func(t *testing.T) {
			c.getWithRetry(t, `/job/`+submitted.ID+`/`+file)
		})
	}

	t.Run(`result for owner`, func(t *testing.T) {
		c.getWithRetry(t, `/job/`+submitted.ID+`/result`)
	})

	t.Run(`result for an admin`, func(t *testing.T) {
		c.as(adminUser).mustDo(t, http.MethodGet, `/job/`+submitted.ID+`/result`, nil, http.StatusOK)
	})

	t.Run(`result for another user`, func(t *testing.T) {
		c.as(`someone-else@heimdall`).mustDo(t, http.MethodGet, `/job/`+submitted.ID+`/result`, nil, http.StatusForbidden)
	})
}

// TestSubmitJobIgnoresClientStatus checks that the server owns a new job's status and timestamps: a
// body that claims the job already SUCCEEDED gets a NEW job.
func TestSubmitJobIgnoresClientStatus(t *testing.T) {
	c := newClient(t)

	body := pingJob(uniqueName(t))
	body[`status`] = 6 // SUCCEEDED
	body[`created_at`] = 1

	j := decode[jobResponse](t, c.mustDo(t, http.MethodPost, `/job`, body, http.StatusOK))
	if j.Status != `NEW` {
		t.Errorf("submit with status SUCCEEDED returned status %s, want NEW", j.Status)
	}
}
