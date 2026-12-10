package heimdall

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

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

// TestCancelJob: a job the store cancels is CANCELING. When there was nothing to cancel, an
// unknown job is a 404 and a finished one a 409.
func TestCancelJob(t *testing.T) {

	boom := errors.New(`boom`)

	tests := []struct {
		name      string
		canceled  bool
		err       error // from Cancel
		statusErr error // from GetStatus
		wantErr   error
		wantCalls []string
	}{
		{name: `canceled`, canceled: true, wantCalls: []string{`Cancel`}},
		{name: `finished`, wantErr: ErrJobCancelFailed, wantCalls: []string{`Cancel`, `GetStatus`}},
		{name: `unknown`, statusErr: errJobNotFound, wantErr: ErrUnknownJobID, wantCalls: []string{`Cancel`, `GetStatus`}},
		{name: `store fails`, err: boom, wantErr: boom, wantCalls: []string{`Cancel`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, jobs := newFakeJobs()
			jobs.canceled, jobs.err, jobs.statusErr = tt.canceled, tt.err, tt.statusErr
			jobs.item = &job.Job{Status: jobStatus.Succeeded}

			got, err := h.cancelJob(context.Background(), &jobRequest{ID: `j1`, User: `carol`})
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("got error %v, want %v", err, tt.wantErr)
			}
			if !reflect.DeepEqual(jobs.calls, tt.wantCalls) {
				t.Errorf("store calls %v, want %v", jobs.calls, tt.wantCalls)
			}
			if jobs.cancel.id != `j1` || jobs.cancel.user != `carol` {
				t.Errorf("canceled %+v, want j1 by carol", jobs.cancel)
			}
			if tt.wantErr == nil && got.(*job.Job).Status != jobStatus.Canceling {
				t.Errorf("returned %+v, want status CANCELING", got)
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
// resolved to, and returned without running. A job that can't be recorded is an error.
func TestSubmitAsyncJobRecordsIt(t *testing.T) {

	boom := errors.New(`boom`)

	for _, storeErr := range []error{nil, boom} {
		t.Run(fmt.Sprint(storeErr), func(t *testing.T) {
			h, jobs := newFakeJobs()
			jobs.err = storeErr
			h.Commands = map[string]*command.Command{`c1`: newCommand(`c1`, status.Active, `alice`, `shell`)}
			h.Clusters = map[string]*cluster.Cluster{`cl1`: newCluster(`cl1`, status.Active, `alice`)}
			h.Commands[`c1`].Tags, h.Commands[`c1`].ClusterTags = tags(`type:shell`), tags(`type:local`)
			h.Clusters[`cl1`].Tags = tags(`type:local`)

			j := &job.Job{
				Object:          object.Object{Name: `j`, Version: `1`, User: `alice`, Context: &heimdallContext.Context{}},
				CommandCriteria: tags(`type:shell`),
				ClusterCriteria: tags(`type:local`),
			}
			got, err := h.submitJob(context.Background(), j)
			if !errors.Is(err, storeErr) {
				t.Fatalf("got error %v, want %v", err, storeErr)
			}
			if i := jobs.insert; i.job != j || i.commandID != `c1` || i.clusterID != `cl1` {
				t.Errorf("inserted %p on %s/%s, want %p on c1/cl1", i.job, i.commandID, i.clusterID, j)
			}
			if storeErr == nil && (got != j || j.IsSync) {
				t.Errorf("returned %v (sync %v), want the async job", got, j.IsSync)
			}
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
