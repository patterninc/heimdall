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

// WHAT: unknown endpoints, job ids and job files return 404. In internal/pkg/heimdall:
//
//	// handler.go statusForError
//	case errors.Is(err, ErrUnknownJobID), errors.Is(err, ErrUnknownEndpoint), errors.Is(err, ErrFileNotFound):
//		return http.StatusNotFound
//	// heimdall.go catch-all: writeAPIError(w, fmt.Errorf("%w: %s %s", ErrUnknownEndpoint, r.Method, r.URL.Path), nil)
//	// job.go getJobFile: fmt.Errorf("%w: %s", ErrFileNotFound, filename)
//
// WHY: all of these return 500 today. Clients and alerting can't tell "you asked for
// something that doesn't exist" from "the server is broken", and 5xx alerts fire on typos.
func TestWantNotFoundReturns404(t *testing.T) {
	t.Skip("want: unknown endpoints, jobs and files return 404")
	c := newClient(t)

	for _, path := range []string{
		`/no-such-endpoint`,
		`/job/00000000-0000-0000-0000-000000000000`,
		`/job/00000000-0000-0000-0000-000000000000/stdout`,
		`/job/00000000-0000-0000-0000-000000000000/no-such-file`,
	} {
		t.Run(path, func(t *testing.T) {
			c.mustDo(t, http.MethodGet, path, nil, http.StatusNotFound)
		})
	}
}
