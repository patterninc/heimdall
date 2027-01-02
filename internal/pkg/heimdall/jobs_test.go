package heimdall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/babourine/x/pkg/build"
	"github.com/babourine/x/pkg/set"

	"github.com/patterninc/heimdall/internal/pkg/janitor"
	heimdallContext "github.com/patterninc/heimdall/pkg/context"
	"github.com/patterninc/heimdall/pkg/object"
	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/command"
	"github.com/patterninc/heimdall/pkg/object/job"
	jobStatus "github.com/patterninc/heimdall/pkg/object/job/status"
	"github.com/patterninc/heimdall/pkg/object/status"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// The job handler tests run against a fake store; the store's behaviour is tested in its package.

// fakeJobs is a JobStore that records what heimdall asks of it and answers from its fields. Its
// queue and janitor methods aren't implemented: the embedded nil interface panics if called.
type fakeJobs struct {
	plugin.JobStore
	item      *job.Job         // returned by Get and GetStatus
	page      *plugin.JobsPage // returned by List
	canceled  bool             // returned by Cancel
	err       error            // returned by Insert, Get, List and Cancel
	statusErr error            // returned by GetStatus

	calls  []string
	query  plugin.JobsQuery
	insert struct {
		job                  *job.Job
		commandID, clusterID string
	}
	cancel struct{ id, user string }

	claimed   []*job.Job // returned by Claim
	runErr    error      // returned by SetRunning
	runAgent  string     // the agent SetRunning was called for
	finishErr error      // returned by Finish
	claim     struct {
		agent string
		limit int
	}
	finished    *job.Job // a copy of the job as Finish received it
	finishAgent string   // the agent Finish was called for
	keepalives  chan int64
}

func (f *fakeJobs) Insert(_ context.Context, j *job.Job, commandID, clusterID string) error {
	f.calls = append(f.calls, `Insert`)
	f.insert.job, f.insert.commandID, f.insert.clusterID = j, commandID, clusterID
	return f.err
}

func (f *fakeJobs) Get(context.Context, string) (*job.Job, error) {
	f.calls = append(f.calls, `Get`)
	return f.item, f.err
}

func (f *fakeJobs) GetStatus(context.Context, string) (*job.Job, error) {
	f.calls = append(f.calls, `GetStatus`)
	return f.item, f.statusErr
}

func (f *fakeJobs) List(_ context.Context, q plugin.JobsQuery) (*plugin.JobsPage, error) {
	f.calls, f.query = append(f.calls, `List`), q
	return f.page, f.err
}

func (f *fakeJobs) Cancel(_ context.Context, id, user string) (bool, error) {
	f.calls = append(f.calls, `Cancel`)
	f.cancel.id, f.cancel.user = id, user
	return f.canceled, f.err
}

func (f *fakeJobs) Claim(_ context.Context, agent string, limit int) ([]*job.Job, error) {
	f.calls = append(f.calls, `Claim`)
	f.claim.agent, f.claim.limit = agent, limit
	return f.claimed, f.err
}

func (f *fakeJobs) SetRunning(_ context.Context, agent string, _ *job.Job) error {
	f.calls, f.runAgent = append(f.calls, `SetRunning`), agent
	return f.runErr
}

func (f *fakeJobs) Finish(_ context.Context, agent string, j *job.Job) error {
	f.calls, f.finishAgent = append(f.calls, `Finish`), agent
	finished := *j
	f.finished = &finished
	return f.finishErr
}

// Keepalive only reports the job on keepalives, so the keepalive goroutine can call it safely.
func (f *fakeJobs) Keepalive(_ context.Context, systemJobID int64, _ string) error {
	f.keepalives <- systemJobID
	return nil
}

func newFakeJobs() (*Heimdall, *fakeJobs) {
	jobs := &fakeJobs{}
	return &Heimdall{Store: &plugin.Store{Jobs: jobs}}, jobs
}

var errJobNotFound = fmt.Errorf("%w: job j1", plugin.ErrNotFound)

// TestJobHandlersMapStoreErrors: the store's ErrNotFound is the API's unknown job_id, and any
// other store error reaches the caller unchanged.
func TestJobHandlersMapStoreErrors(t *testing.T) {

	ctx := context.Background()
	req := &jobRequest{ID: `j1`}
	boom := errors.New(`boom`)

	handlers := []struct {
		name string
		call func(h *Heimdall) (any, error)
	}{
		{`get`, func(h *Heimdall) (any, error) { return h.getJob(ctx, req) }},
		{`get status`, func(h *Heimdall) (any, error) { return h.getJobStatus(ctx, req) }},
	}
	for _, hd := range handlers {
		for _, se := range []struct {
			name string
			err  error
			want error
		}{
			{`not found`, errJobNotFound, ErrUnknownJobID},
			{`other`, boom, boom},
		} {
			t.Run(hd.name+`/`+se.name, func(t *testing.T) {
				h, jobs := newFakeJobs()
				jobs.err, jobs.statusErr = se.err, se.err
				if _, err := hd.call(h); !errors.Is(err, se.want) {
					t.Errorf("got error %v, want %v", err, se.want)
				}
			})
		}
	}

}

// TestCancelJob: a job's owner or an admin can cancel it, and it becomes CANCELING; anyone else
// gets a 403 and the job is left alone. An unknown job is a 404, and one with nothing left to
// cancel a 409.
func TestCancelJob(t *testing.T) {

	boom := errors.New(`boom`)
	admins := &Admins{Users: *set.New([]string{`root`}), Groups: *set.New([]string{`ops`})}

	tests := []struct {
		name       string
		noAdmins   bool // no admins section: every identified caller is an admin
		caller     plugin.Caller
		canceled   bool  // what Cancel returns
		err        error // from Cancel
		statusErr  error // from GetStatus
		wantStatus int   // HTTP status of the error; 0: no error
		wantCalls  []string
	}{
		{name: `owner`, caller: plugin.Caller{User: `carol`}, canceled: true, wantCalls: []string{`GetStatus`, `Cancel`}},
		{name: `admin by user`, caller: plugin.Caller{User: `root`}, canceled: true, wantCalls: []string{`GetStatus`, `Cancel`}},
		{name: `admin by group`, caller: plugin.Caller{User: `dave`, Groups: *set.New([]string{`ops`})}, canceled: true, wantCalls: []string{`GetStatus`, `Cancel`}},
		{name: `another user`, caller: plugin.Caller{User: `mallory`}, canceled: true, wantStatus: http.StatusForbidden, wantCalls: []string{`GetStatus`}},
		{name: `another user in another group`, caller: plugin.Caller{User: `mallory`, Groups: *set.New([]string{`data`})}, canceled: true, wantStatus: http.StatusForbidden, wantCalls: []string{`GetStatus`}},
		{name: `finished`, caller: plugin.Caller{User: `carol`}, wantStatus: http.StatusConflict, wantCalls: []string{`GetStatus`, `Cancel`}},
		{name: `unknown`, caller: plugin.Caller{User: `carol`}, statusErr: errJobNotFound, wantStatus: http.StatusNotFound, wantCalls: []string{`GetStatus`}},
		{name: `store fails`, caller: plugin.Caller{User: `carol`}, err: boom, wantStatus: http.StatusInternalServerError, wantCalls: []string{`GetStatus`, `Cancel`}},
		{name: `no admins section: another user`, noAdmins: true, caller: plugin.Caller{User: `mallory`}, canceled: true, wantCalls: []string{`GetStatus`, `Cancel`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, jobs := newFakeJobs()
			if !tt.noAdmins {
				h.Admins = admins
			}
			jobs.canceled, jobs.err, jobs.statusErr = tt.canceled, tt.err, tt.statusErr
			jobs.item = &job.Job{User: `carol`, Status: jobStatus.Running}

			ctx := context.WithValue(context.Background(), callerKey, tt.caller)
			got, err := h.cancelJob(ctx, &jobRequest{ID: `j1`, User: tt.caller.User})
			if gotStatus := statusOf(err); gotStatus != tt.wantStatus {
				t.Fatalf("got error %v (status %d), want status %d", err, gotStatus, tt.wantStatus)
			}
			if !reflect.DeepEqual(jobs.calls, tt.wantCalls) {
				t.Errorf("store calls %v, want %v", jobs.calls, tt.wantCalls)
			}
			if slices.Contains(jobs.calls, `Cancel`) && (jobs.cancel.id != `j1` || jobs.cancel.user != tt.caller.User) {
				t.Errorf("canceled %+v, want j1 by %s", jobs.cancel, tt.caller.User)
			}
			if tt.wantStatus == 0 && got.(*job.Job).Status != jobStatus.Canceling {
				t.Errorf("returned %+v, want status CANCELING", got)
			}
		})
	}

}

// statusOf is the HTTP status the API answers err with; 0 for no error.
func statusOf(err error) int {
	if err == nil {
		return 0
	}
	return statusForError(err)
}

// TestGetJobResult: a job's owner or a listed admin can read its result; anyone else gets a 403,
// before the job's status is checked. Without an admins section only the owner can. A job that didn't succeed has no result: a
// 404 for the owner and admins alike.
func TestGetJobResult(t *testing.T) {

	admins := &Admins{Users: *set.New([]string{`root`}), Groups: *set.New([]string{`ops`})}
	const result = `{"columns":[],"data":[]}`

	tests := []struct {
		name       string
		noAdmins   bool // no admins section
		caller     plugin.Caller
		status     jobStatus.Status
		wantStatus int
	}{
		{name: `owner`, caller: plugin.Caller{User: `carol`}, status: jobStatus.Succeeded, wantStatus: http.StatusOK},
		{name: `admin by user`, caller: plugin.Caller{User: `root`}, status: jobStatus.Succeeded, wantStatus: http.StatusOK},
		{name: `admin by group`, caller: plugin.Caller{User: `dave`, Groups: *set.New([]string{`ops`})}, status: jobStatus.Succeeded, wantStatus: http.StatusOK},
		{name: `another user`, caller: plugin.Caller{User: `mallory`}, status: jobStatus.Succeeded, wantStatus: http.StatusForbidden},
		{name: `another user in another group`, caller: plugin.Caller{User: `mallory`, Groups: *set.New([]string{`data`})}, status: jobStatus.Succeeded, wantStatus: http.StatusForbidden},
		{name: `owner, job failed`, caller: plugin.Caller{User: `carol`}, status: jobStatus.Failed, wantStatus: http.StatusNotFound},
		{name: `admin, job failed`, caller: plugin.Caller{User: `root`}, status: jobStatus.Failed, wantStatus: http.StatusNotFound},
		{name: `another user, job failed`, caller: plugin.Caller{User: `mallory`}, status: jobStatus.Failed, wantStatus: http.StatusForbidden},
		{name: `no admins section: another user`, noAdmins: true, caller: plugin.Caller{User: `mallory`}, status: jobStatus.Succeeded, wantStatus: http.StatusForbidden},
		{name: `no admins section: owner`, noAdmins: true, caller: plugin.Caller{User: `carol`}, status: jobStatus.Succeeded, wantStatus: http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, jobs := newFakeJobs()
			if !tt.noAdmins {
				h.Admins = admins
			}
			jobs.item = &job.Job{User: `carol`, Status: tt.status}
			h.ResultDirectory = t.TempDir()
			if err := os.MkdirAll(filepath.Join(h.ResultDirectory, `j1`), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(h.ResultDirectory, `j1`, resultFilename), []byte(result), 0o600); err != nil {
				t.Fatal(err)
			}

			r := httptest.NewRequest(http.MethodGet, `/api/v1/job/j1/result`, nil)
			r.SetPathValue(`id`, `j1`)
			r.SetPathValue(`file`, resultFile)
			r = r.WithContext(context.WithValue(r.Context(), callerKey, tt.caller))
			w := httptest.NewRecorder()
			h.getJobFile(w, r)

			if w.Code != tt.wantStatus {
				t.Fatalf("got status %d (%s), want %d", w.Code, w.Body, tt.wantStatus)
			}
			if tt.wantStatus == http.StatusOK && w.Body.String() != result {
				t.Errorf("got body %q, want %q", w.Body, result)
			}
		})
	}

}

// TestGetJobs turns the query string into the store's query and the page into a resultset. A
// status list of only unknown names matches nothing, without asking the store; a bad cursor is the
// client's mistake.
func TestGetJobs(t *testing.T) {

	listed := []*job.Job{{Object: object.Object{ID: `j1`}}}
	boom := errors.New(`boom`)

	tests := []struct {
		name       string
		filter     jobsFilter
		page       *plugin.JobsPage
		storeErr   error
		wantQuery  plugin.JobsQuery
		wantResult *resultset
		wantErr    error
	}{
		{
			name:       `last page`,
			filter:     jobsFilter{Name: `n%`, Status: `running`},
			page:       &plugin.JobsPage{Jobs: listed},
			wantQuery:  plugin.JobsQuery{Name: `n%`, Statuses: []jobStatus.Status{jobStatus.Running}},
			wantResult: &resultset{Data: listed},
		},
		{
			name:       `more pages`,
			filter:     jobsFilter{Cursor: `c1`, Limit: `5`},
			page:       &plugin.JobsPage{Jobs: listed, Next: `c2`},
			wantQuery:  plugin.JobsQuery{Cursor: `c1`, Limit: 5},
			wantResult: &resultset{Data: listed, HasMore: true, NextCursor: `c2`},
		},
		{name: `only unknown statuses`, filter: jobsFilter{Status: `DONE`}, wantResult: &resultset{}},
		{name: `bad cursor`, storeErr: fmt.Errorf("%w: garbage", plugin.ErrInvalidCursor), wantErr: ErrInvalidCursor},
		{name: `store fails`, storeErr: boom, wantErr: boom},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, jobs := newFakeJobs()
			jobs.page, jobs.err = tt.page, tt.storeErr

			got, err := h.getJobs(context.Background(), &tt.filter)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("got error %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr != nil {
				return
			}
			if tt.page == nil && jobs.calls != nil {
				t.Errorf("store calls %v, want none", jobs.calls)
			}
			if tt.page != nil && !reflect.DeepEqual(jobs.query, tt.wantQuery) {
				t.Errorf("query %+v, want %+v", jobs.query, tt.wantQuery)
			}
			if !reflect.DeepEqual(got, tt.wantResult) {
				t.Errorf("returned %+v, want %+v", got, tt.wantResult)
			}
		})
	}

}

// TestSubmitAsyncJobRecordsIt: an async job is recorded against the command and cluster it
// resolved to, and returned without running. A job that can't be recorded is an error. When the
// store finds its command or cluster no longer active, no pair matches.
func TestSubmitAsyncJobRecordsIt(t *testing.T) {

	boom := errors.New(`boom`)

	tests := []struct {
		name              string
		storeErr, wantErr error
	}{
		{`recorded`, nil, nil},
		{`store fails`, boom, boom},
		{`no longer active`, fmt.Errorf("%w: command c1", plugin.ErrNotFound), ErrCommandClusterPairNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, jobs := newFakeJobs()
			jobs.err = tt.storeErr
			h.Commands = map[string]*command.Command{`c1`: newCommand(`c1`, status.Active, `alice`, `shell`)}
			h.Clusters = map[string]*cluster.Cluster{`cl1`: newCluster(`cl1`, status.Active, `alice`)}
			h.Commands[`c1`].Tags, h.Commands[`c1`].ClusterTags = tags(`type:shell`), tags(`type:local`)
			h.Clusters[`cl1`].Tags = tags(`type:local`)

			req := &submitJobRequest{
				Name: `j`, Version: `1`, User: `alice`, Context: &heimdallContext.Context{},
				CommandCriteria: tags(`type:shell`),
				ClusterCriteria: tags(`type:local`),
			}
			got, err := h.submitJob(context.Background(), req)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("got error %v, want %v", err, tt.wantErr)
			}
			i := jobs.insert
			if i.job == nil || i.job.Name != `j` || i.commandID != `c1` || i.clusterID != `cl1` {
				t.Fatalf("inserted %+v on %s/%s, want job j on c1/cl1", i.job, i.commandID, i.clusterID)
			}
			if tt.wantErr == nil && (got != i.job || i.job.IsSync) {
				t.Errorf("returned %v (sync %v), want the recorded async job", got, i.job.IsSync)
			}
		})
	}

}

// TestSubmitJobTakesOnlyClientFields: a submit body sets the fields a client owns, and nothing the
// server owns. A client that sends status SUCCEEDED, timestamps, a result or attributes gets a NEW
// job with a server-issued id, as if it hadn't sent them.
func TestSubmitJobTakesOnlyClientFields(t *testing.T) {

	h, jobs := newFakeJobs()
	h.Commands = map[string]*command.Command{`c1`: newCommand(`c1`, status.Active, `alice`, `shell`)}
	h.Clusters = map[string]*cluster.Cluster{`cl1`: newCluster(`cl1`, status.Active, `alice`)}
	h.Commands[`c1`].Tags, h.Commands[`c1`].ClusterTags = tags(`type:shell`), tags(`type:local`)
	h.Clusters[`cl1`].Tags = tags(`type:local`)

	body := `{
		"name": "j", "version": "2", "description": "d", "user": "alice",
		"tags": ["team:data"], "context": {"query": "select 1"},
		"command_criteria": ["type:shell"], "cluster_criteria": ["type:local"], "store_result_sync": true,
		"id": "mine", "status": 6, "created_at": 1, "updated_at": 2, "error": "e", "is_sync": true,
		"command_id": "other", "cluster_id": "other", "canceled_by": "bob",
		"job_attributes": {"k": {"kind": "x", "value": "v"}}, "result": {"columns": []}
	}`
	var req submitJobRequest
	if err := json.Unmarshal([]byte(body), &req); err != nil {
		t.Fatal(err)
	}
	if _, err := h.submitJob(context.Background(), &req); err != nil {
		t.Fatal(err)
	}

	j := jobs.insert.job
	if j == nil {
		t.Fatal("no job recorded")
	}
	if j.Name != `j` || j.Version != `2` || j.Description != `d` || j.User != `alice` || !j.StoreResultSync ||
		!j.Tags.Has(`team:data`) || (*j.Context)[`query`] != `select 1` ||
		!j.CommandCriteria.Has(`type:shell`) || !j.ClusterCriteria.Has(`type:local`) {
		t.Errorf("client fields not taken: %+v", j)
	}
	if j.ID == `mine` || j.Status != jobStatus.New || j.CreatedAt != 0 || j.UpdatedAt != 0 || j.Error != `` ||
		j.IsSync || j.CommandID != `` || j.ClusterID != `` || j.CanceledBy != `` || j.JobAttributes != nil || j.Result != nil {
		t.Errorf("server fields taken from the body: %+v", j)
	}

}

// okHandler is a command plugin whose job always succeeds.
type okHandler struct{ fakeHandler }

func (okHandler) Execute(context.Context, *plugin.Runtime, *job.Job, *cluster.Cluster) error {
	return nil
}

// TestSubmitSyncJobRecordsItBeforeReturning: a sync job is in the store when submit returns, so its
// id can be looked up straight away, and a record that can't be written reaches the caller.
func TestSubmitSyncJobRecordsItBeforeReturning(t *testing.T) {

	boom := errors.New(`boom`)

	for _, storeErr := range []error{nil, boom} {
		t.Run(fmt.Sprint(storeErr), func(t *testing.T) {
			dir := t.TempDir()
			h, jobs := newFakeJobs()
			jobs.err = storeErr
			h.Build = &build.Build{}
			h.Janitor = &janitor.Janitor{}
			h.JobsDirectory = filepath.Join(dir, `jobs`)
			h.ArchiveDirectory = filepath.Join(dir, `archive`)
			h.ResultDirectory = filepath.Join(dir, `result`)
			h.Commands = map[string]*command.Command{`c1`: newCommand(`c1`, status.Active, `alice`, `shell`)}
			h.Clusters = map[string]*cluster.Cluster{`cl1`: newCluster(`cl1`, status.Active, `alice`)}
			h.Commands[`c1`].IsSync = true
			h.Commands[`c1`].Tags, h.Commands[`c1`].ClusterTags = tags(`type:shell`), tags(`type:local`)
			h.Clusters[`cl1`].Tags = tags(`type:local`)
			h.commandHandlers = map[string]plugin.Handler{`c1`: okHandler{}}

			req := &submitJobRequest{
				Name: `j`, Version: `1`, User: `alice`, Context: &heimdallContext.Context{},
				CommandCriteria: tags(`type:shell`), ClusterCriteria: tags(`type:local`),
				StoreResultSync: true, // store results before returning, so nothing outlives the test
			}
			got, err := h.submitJob(context.Background(), req)

			i := jobs.insert
			if i.job == nil || got != i.job || i.commandID != `c1` || i.clusterID != `cl1` {
				t.Fatalf("submit returned %v with %+v recorded on %s/%s, want the returned job recorded on c1/cl1",
					got, i.job, i.commandID, i.clusterID)
			}
			if !errors.Is(err, storeErr) {
				t.Errorf("got error %v, want %v", err, storeErr)
			}
			if !i.job.IsSync || i.job.Status != jobStatus.Succeeded {
				t.Errorf("recorded sync %v status %v, want a sync SUCCEEDED job", i.job.IsSync, i.job.Status)
			}

			// runtime.Close archives the working directory in the background, then removes it
			waitUntil(t, func() bool {
				_, err := os.Stat(filepath.Join(h.JobsDirectory, i.job.ID))
				return os.IsNotExist(err)
			})
		})
	}

}

// TestJobStatuses lists every job status by name, sorted: the API's answer needs no database.
func TestJobStatuses(t *testing.T) {
	res, err := (&Heimdall{}).getJobStatuses(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}

	want := []string{`ACCEPTED`, `CANCELED`, `CANCELING`, `FAILED`, `KILLED`, `NEW`, `RUNNING`, `SUCCEEDED`}
	if !reflect.DeepEqual(res, want) {
		t.Errorf("got %v, want %v", res, want)
	}
}
