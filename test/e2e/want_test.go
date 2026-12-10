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

// WHAT: a sync job is recorded before submit returns. In internal/pkg/heimdall/job.go submitJob:
//
//	err = h.runJob(ctx, j, command, cluster, false)
//	if insertErr := h.Store.Jobs.Insert(ctx, j, command.ID, cluster.ID); insertErr != nil {
//		return j, errors.Join(err, fmt.Errorf("record sync job: %w", insertErr))
//	}
//	return j, err
//
// (today: `go h.Store.Jobs.Insert(...)`, with the error dropped)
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
