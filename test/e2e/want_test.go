package e2e

import (
	"net/http"
	"testing"
)

// WHAT: submitJob must ignore client-set server fields (status, created_at, updated_at) and
// decode the body into a request type that only has the fields a client may set:
//
//	type submitJobRequest struct {
//		Name            string           `json:"name"`
//		Version         string           `json:"version"`
//		Description     string           `json:"description"`
//		Context         *context.Context `json:"context"`
//		CommandCriteria *set.Set[string] `json:"command_criteria"`
//		ClusterCriteria *set.Set[string] `json:"cluster_criteria"`
//	}
//	// handler: payloadHandler(h.submitJob) with *submitJobRequest; submitJob builds job.Job from it.
//
// WHY: the handler unmarshals the body straight into job.Job, and job.Init only defaults the
// status when it is zero. A client can submit {"status": 6} and the job is stored as SUCCEEDED
// without ever running (mass assignment; Phase 3 "explicit request types").
func TestWantSubmitJobIgnoresClientStatus(t *testing.T) {
	t.Skip("want: server owns job status on submit")
	c := newClient(t)

	body := pingJob(uniqueName(t))
	body[`status`] = 6 // job status SUCCEEDED; job status has no JSON decoder, so it takes the int
	body[`created_at`] = 1

	j := decode[jobResponse](t, c.mustDo(t, http.MethodPost, `/job`, body, http.StatusOK))
	if j.Status != `NEW` {
		t.Errorf("submit with status SUCCEEDED returned status %s, want NEW", j.Status)
	}
}

// WHAT: API routes must match exact paths, not prefixes. In internal/pkg/heimdall/heimdall.go:
//
//	apiRouter.Methods(methodPOST).Path(`/job`).HandlerFunc(payloadHandler(h.submitJob))
//	// ...and Path instead of PathPrefix for every other API route
//
// WHY: with PathPrefix, POST /api/v1/jobs (or /jobsXYZ) matches `/job` and submits a job.
// A typo in a client turns into a real job instead of a 404/405.
func TestWantExactRouteMatching(t *testing.T) {
	t.Skip("want: API routes match exact paths")
	c := newClient(t)

	status, data := c.do(t, http.MethodPost, `/jobs`, pingJob(uniqueName(t)))
	if status != http.StatusNotFound && status != http.StatusMethodNotAllowed {
		t.Errorf("POST /jobs: status %d, want 404 or 405; body: %s", status, data)
	}
}

// WHAT: unknown endpoints, job, command and cluster ids, and job files return 404. In
// internal/pkg/heimdall:
//
//	// handler.go statusForError
//	case errors.Is(err, ErrUnknownJobID), errors.Is(err, ErrUnknownCommandID),
//		errors.Is(err, ErrUnknownClusterID), errors.Is(err, ErrUnknownEndpoint), errors.Is(err, ErrFileNotFound):
//		return http.StatusNotFound
//	// heimdall.go catch-all: writeAPIError(w, fmt.Errorf("%w: %s %s", ErrUnknownEndpoint, r.Method, r.URL.Path), nil)
//	// job.go getJobFile: fmt.Errorf("%w: %s", ErrFileNotFound, filename)
//
// WHY: all of these return 500 today. Clients and alerting can't tell "you asked for
// something that doesn't exist" from "the server is broken", and 5xx alerts fire on typos.
func TestWantNotFoundReturns404(t *testing.T) {
	t.Skip("want: unknown endpoints, ids and files return 404")
	c := newClient(t)

	for _, path := range []string{
		`/no-such-endpoint`,
		`/job/00000000-0000-0000-0000-000000000000`,
		`/job/00000000-0000-0000-0000-000000000000/stdout`,
		`/job/00000000-0000-0000-0000-000000000000/no-such-file`,
		`/command/no-such-command`,
		`/command/no-such-command/status`,
		`/cluster/no-such-cluster`,
		`/cluster/no-such-cluster/status`,
		`/cluster/no-such-cluster/health`,
	} {
		t.Run(pathName(path), func(t *testing.T) {
			c.mustDo(t, http.MethodGet, path, nil, http.StatusNotFound)
		})
	}
}

// WHAT: cancelling a job that already finished returns 409 Conflict. In internal/pkg/heimdall:
//
//	// handler.go statusForError
//	case errors.Is(err, ErrJobCancelFailed):
//		return http.StatusConflict
//
// (cancelJob already returns ErrJobCancelFailed when the update matches no row; the unknown-id
// case should become ErrUnknownJobID first, so it gets a 404 instead.)
//
// WHY: it returns 500 today, so a client can't tell "too late, the job already finished" from
// "the server is broken", and a routine race shows up as a server error.
func TestWantCancelFinishedJobConflicts(t *testing.T) {
	t.Skip("want: cancelling a finished job returns 409")
	c := newClient(t)

	submitted := c.submitPing(t)
	c.waitForJob(t, submitted.ID)

	status, data := c.do(t, http.MethodPost, `/job/`+submitted.ID+`/cancel`, nil)
	if status != http.StatusConflict {
		t.Errorf("cancel of a finished job: status %d, want 409; body: %s", status, data)
	}
}

// WHAT: only the job's owner can cancel it. The cancel update must match the user too:
//
//	-- queries/job/status_cancel_update.sql
//	where job_id = $1 and username = $2 and job_status_id not in (4, 5, 6, 8);
//	// cancelJob: no row matched -> look the job up; exists but not ours -> ErrCallerNotAllowed (403)
//
// WHY: today any caller can cancel any job: the query records the canceller in canceled_by but
// never compares it with the job's user. Phase 3 adds roles (admins may cancel anything); this
// want covers the default case.
func TestWantCancelOnlyByOwner(t *testing.T) {
	t.Skip("want: only the job owner can cancel it")
	c := newClient(t)

	submitted := c.submitJob(t, shellJob(uniqueName(t), `sleep`, `300`))
	c.waitForStatus(t, submitted.ID, `RUNNING`, jobTimeout)
	// stop the sleep whichever way the assertion goes
	t.Cleanup(func() { c.do(t, http.MethodPost, `/job/`+submitted.ID+`/cancel`, nil) })

	status, data := c.as(`someone-else@heimdall`).do(t, http.MethodPost, `/job/`+submitted.ID+`/cancel`, nil)
	if status != http.StatusForbidden {
		t.Errorf("cancel by another user: status %d, want 403; body: %s", status, data)
	}
}

// WHAT: a malformed /jobs cursor is a client error. In internal/pkg/heimdall:
//
//	// job_dal.go getJobs
//	if err != nil {
//		return nil, fmt.Errorf("%w: %w", ErrBadRequest, err)
//	}
//	// handler.go statusForError
//	case errors.Is(err, ErrBadRequest):
//		return http.StatusBadRequest
//
// WHY: it returns 500 today. A stale or hand-edited cursor is the client's mistake; reporting it
// as a server error hides real server errors and points the client at the wrong fix.
func TestWantBadCursorReturns400(t *testing.T) {
	t.Skip("want: a malformed /jobs cursor returns 400")
	c := newClient(t)

	c.mustDo(t, http.MethodGet, `/jobs?cursor=not-a-cursor`, nil, http.StatusBadRequest)
}

// WHAT: a sync job is recorded before submit returns. In internal/pkg/heimdall/job.go submitJob:
//
//	err = h.runJob(ctx, j, command, cluster, false)
//	if _, insertErr := h.insertJob(j, cluster.ID, command.ID); insertErr != nil {
//		return j, errors.Join(err, fmt.Errorf("record sync job: %w", insertErr))
//	}
//	return j, err
//
// (today: `go h.insertJob(...)`, with the error dropped)
//
// WHY: the client gets a job id back before the job exists in the database, so an immediate
// GET /job/{id} fails (TestSyncJob needs a retry), and if the insert fails the job's record is
// lost silently: no history, no files listing, nothing to debug with. Phase 3 "fire-and-forget
// insert for sync jobs".
func TestWantSyncJobRecordedBeforeReturn(t *testing.T) {
	t.Skip("want: a sync job is in the database when submit returns")
	c := newClient(t)

	done := c.submitJob(t, shellJob(uniqueName(t), `echo-sync`, `hello`))
	c.mustDo(t, http.MethodGet, `/job/`+done.ID, nil, http.StatusOK)
}
