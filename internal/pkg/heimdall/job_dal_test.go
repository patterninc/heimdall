package heimdall

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/patterninc/heimdall/internal/pkg/database"
	heimdallContext "github.com/patterninc/heimdall/pkg/context"
	"github.com/patterninc/heimdall/pkg/object"
	"github.com/patterninc/heimdall/pkg/object/job"
	jobStatus "github.com/patterninc/heimdall/pkg/object/job/status"
	"github.com/patterninc/heimdall/pkg/object/status"
)

// jobView is what the DAL stores for a job, in a form reflect.DeepEqual can compare.
type jobView struct {
	ID, Name, Version, User, Description, Error, CanceledBy string
	Status                                                  jobStatus.Status
	IsSync, StoreResultSync                                 bool
	CommandID, CommandName, ClusterID, ClusterName          string
	Tags, CommandCriteria, ClusterCriteria                  []string
	Context                                                 map[string]any
	Attributes                                              map[string]job.Attribute
}

func viewJob(j *job.Job) jobView {
	v := jobView{
		ID: j.ID, Name: j.Name, Version: j.Version, User: j.User, Description: j.Description,
		Error: j.Error, CanceledBy: j.CanceledBy, Status: j.Status,
		IsSync: j.IsSync, StoreResultSync: j.StoreResultSync,
		CommandID: j.CommandID, CommandName: j.CommandName, ClusterID: j.ClusterID, ClusterName: j.ClusterName,
		Tags: sorted(j.Tags), CommandCriteria: sorted(j.CommandCriteria), ClusterCriteria: sorted(j.ClusterCriteria),
		Attributes: j.JobAttributes,
	}
	if j.Context != nil {
		v.Context = map[string]any(*j.Context)
	}
	return v
}

// jobFixture is a command and a cluster for jobs to point at.
type jobFixture struct {
	h       *Heimdall
	command string // id, which is also its name
	cluster string
}

func newJobFixture(t *testing.T) *jobFixture {
	t.Helper()
	h := newDAL(t)
	f := &jobFixture{h: h, command: uniqueID(`cmd`), cluster: uniqueID(`cl`)}
	mustSubmitCommand(t, h, newCommand(f.command, status.Active, `alice`, `shell`))
	mustSubmitCluster(t, h, newCluster(f.cluster, status.Active, `alice`))
	return f
}

// newJob builds a job as submitJob hands it to insertJob: Job.Init always adds an `_id:` tag
// (see TestWantJobInsertWithEmptyCriteria for what an empty set does).
func (f *jobFixture) newJob(id string, s jobStatus.Status, user string, jobTags ...string) *job.Job {
	return &job.Job{
		Object: object.Object{
			ID: id, Name: id, Version: `1`, User: user, Description: `a job`,
			Tags:    tags(append(jobTags, `_id:`+id)...),
			Context: &heimdallContext.Context{`query`: `select 1`},
		},
		Status:          s,
		CommandCriteria: tags(`type:shell`),
		ClusterCriteria: tags(`type:local`),
	}
}

// insert stores j and returns it as getJob reads it back.
func (f *jobFixture) insert(t *testing.T, j *job.Job) *job.Job {
	t.Helper()
	if _, err := f.h.insertJob(j, f.cluster, f.command); err != nil {
		t.Fatal(err)
	}
	return f.get(t, j.ID)
}

func (f *jobFixture) get(t *testing.T, id string) *job.Job {
	t.Helper()
	got, err := f.h.getJob(context.Background(), &jobRequest{ID: id})
	if err != nil {
		t.Fatal(err)
	}
	return got.(*job.Job)
}

// want is what getJob returns for j: j plus the command and cluster it was stored against.
func (f *jobFixture) want(j *job.Job) jobView {
	v := viewJob(j)
	v.CommandID, v.CommandName, v.ClusterID, v.ClusterName = f.command, f.command, f.cluster, f.cluster
	return v
}

func (f *jobFixture) hasActiveRow(t *testing.T, systemID int64) bool {
	t.Helper()
	sess, err := f.h.Database.NewSession(false)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	row, err := sess.QueryRow(`select count(*) from active_jobs where system_job_id = $1`, systemID)
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := row.Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n > 0
}

// TestJobInsert stores a job and reads it back with its context (secrets included), tags and
// criteria. Async jobs also get an active_jobs row for an agent to claim; sync jobs don't.
func TestJobInsert(t *testing.T) {
	f := newJobFixture(t)

	for _, isSync := range []bool{false, true} {
		name := map[bool]string{false: `async`, true: `sync`}[isSync]
		t.Run(name, func(t *testing.T) {
			j := f.newJob(uniqueID(`job`), jobStatus.New, `alice`, `a`, `b`)
			j.IsSync, j.StoreResultSync = isSync, true
			j.Context = &heimdallContext.Context{`password`: `s3cret`, `nested`: map[string]any{`token`: `t0k`}}

			got := f.insert(t, j)
			if !reflect.DeepEqual(viewJob(got), f.want(j)) {
				t.Errorf("got %+v, want %+v", viewJob(got), f.want(j))
			}
			if active := f.hasActiveRow(t, got.SystemID); active == isSync {
				t.Errorf("active_jobs row: %v, want %v", active, !isSync)
			}
		})
	}
}

// WHAT: inserting a job with empty criteria stores none, instead of failing. Same fix as
// TestWantCommandUpsertClearsTags, in insertJob, for tags and both criteria:
//
//	if j.CommandCriteria != nil && j.CommandCriteria.Len() > 0 { /* insert */ }
//
// WHY: `len(tagItems) > 0` is always true, so an empty set renders `values ;`. resolveJob treats
// an empty criteria set as "matches anything", so POST /job with `"cluster_criteria": []` gets
// a command and cluster, then fails to insert with a SQL syntax error. For a sync job the
// insert runs in a goroutine after the job ran, so the job runs and is never recorded.
func TestWantJobInsertWithEmptyCriteria(t *testing.T) {
	t.Skip("want: a job with empty criteria is stored")
	f := newJobFixture(t)

	j := f.newJob(uniqueID(`job`), jobStatus.New, `alice`, `a`)
	j.CommandCriteria, j.ClusterCriteria = tags(), tags()

	if got := f.insert(t, j); !reflect.DeepEqual(viewJob(got), f.want(j)) {
		t.Errorf("got %+v, want %+v", viewJob(got), f.want(j))
	}
}

// TestJobStatusUpdate records an async job's outcome: status, error (cut to the column's 1024
// characters) and attributes, and releases its active_jobs row. A later update without
// attributes keeps the ones already stored.
func TestJobStatusUpdate(t *testing.T) {
	f := newJobFixture(t)
	ctx := context.Background()

	j := f.insert(t, f.newJob(uniqueID(`job`), jobStatus.New, `alice`))
	res, err := f.h.getJobStatus(ctx, &jobRequest{ID: j.ID})
	if err != nil {
		t.Fatal(err)
	}
	if s := res.(*job.Job); s.Status != jobStatus.New || s.User != `alice` {
		t.Errorf("status before update: %v by %s, want %v by alice", s.Status, s.User, jobStatus.New)
	}

	attributes := map[string]job.Attribute{`log`: {Kind: job.AttributeKindLink, Value: `https://example.com/log`}}
	j.Status, j.Error, j.JobAttributes = jobStatus.Failed, strings.Repeat(`e`, 2000), attributes
	jobErr := errors.New(`plugin failed`)
	if err := f.h.updateAsyncJobStatus(j, jobErr); err != jobErr {
		t.Errorf("updateAsyncJobStatus returned %v, want the job's own error back", err)
	}

	got := f.get(t, j.ID)
	if got.Status != jobStatus.Failed || got.Error != strings.Repeat(`e`, 1024) || !reflect.DeepEqual(got.JobAttributes, attributes) {
		t.Errorf("after update: status %v, error of %d chars, attributes %v; want %v, 1024, %v",
			got.Status, len(got.Error), got.JobAttributes, jobStatus.Failed, attributes)
	}
	if f.hasActiveRow(t, j.SystemID) {
		t.Error("active_jobs row still there after the final status")
	}

	j.JobAttributes = nil
	if err := f.h.updateAsyncJobStatus(j, nil); err != nil {
		t.Fatal(err)
	}
	if got := f.get(t, j.ID); !reflect.DeepEqual(got.JobAttributes, attributes) {
		t.Errorf("attributes after an update without any: %v, want %v kept", got.JobAttributes, attributes)
	}
}

// TestJobCancel moves unfinished jobs to CANCELING and records who asked. Finished jobs are
// left as they are.
func TestJobCancel(t *testing.T) {
	f := newJobFixture(t)
	ctx := context.Background()

	tests := []struct {
		name       string
		from       jobStatus.Status
		cancelable bool
	}{
		{`NEW`, jobStatus.New, true},
		{`ACCEPTED`, jobStatus.Accepted, true},
		{`RUNNING`, jobStatus.Running, true},
		{`CANCELING`, jobStatus.Canceling, true},
		{`FAILED`, jobStatus.Failed, false},
		{`KILLED`, jobStatus.Killed, false},
		{`SUCCEEDED`, jobStatus.Succeeded, false},
		{`CANCELED`, jobStatus.Canceled, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			j := f.insert(t, f.newJob(uniqueID(`job`), tt.from, `alice`))

			_, err := f.h.cancelJob(ctx, &jobRequest{ID: j.ID, User: `carol`})
			want := viewJob(j)
			if tt.cancelable {
				if err != nil {
					t.Fatal(err)
				}
				want.Status, want.CanceledBy = jobStatus.Canceling, `carol`
			} else if !errors.Is(err, ErrJobCancelFailed) {
				t.Errorf("got error %v, want %v", err, ErrJobCancelFailed)
			}

			if got := viewJob(f.get(t, j.ID)); !reflect.DeepEqual(got, want) {
				t.Errorf("after cancel: got %+v, want %+v", got, want)
			}
		})
	}
}

func TestJobUnknownID(t *testing.T) {
	h := newDAL(t)
	ctx := context.Background()
	unknown := &jobRequest{ID: uniqueID(`missing`), User: `bob`}

	tests := []struct {
		name string
		call func() (any, error)
		want error
	}{
		{`get`, func() (any, error) { return h.getJob(ctx, unknown) }, ErrUnknownJobID},
		{`get status`, func() (any, error) { return h.getJobStatus(ctx, unknown) }, ErrUnknownJobID},
		{`cancel`, func() (any, error) { return h.cancelJob(ctx, unknown) }, ErrJobCancelFailed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := tt.call(); !errors.Is(err, tt.want) {
				t.Errorf("got error %v, want %v", err, tt.want)
			}
		})
	}
}

// listJobIDs runs getJobs and returns the ids it lists without prefix, and the resultset.
func listJobIDs(t *testing.T, h *Heimdall, prefix string, filter database.Filter) ([]string, *resultset) {
	t.Helper()
	filter[`name`] = prefix + `-%`
	res, err := h.getJobs(context.Background(), &filter)
	if err != nil {
		t.Fatal(err)
	}
	rs := res.(*resultset)
	var ids []string
	for _, j := range rs.Data.([]*job.Job) {
		ids = append(ids, strings.TrimPrefix(j.ID, prefix+`-`))
	}
	return ids, rs
}

// TestJobListFilters lists three jobs under a prefix no other test uses. Tag filters must all
// match (AND).
func TestJobListFilters(t *testing.T) {
	f := newJobFixture(t)
	prefix := uniqueID(`ls`)

	f.insert(t, f.newJob(prefix+`-a`, jobStatus.New, `alice`, `t1`, `t2`))
	f.insert(t, f.newJob(prefix+`-b`, jobStatus.Running, `bob`, `t1`))
	f.insert(t, f.newJob(prefix+`-c`, jobStatus.Succeeded, `alice`, `t2`))

	tests := []struct {
		name   string
		filter database.Filter
		want   []string // newest first
	}{
		{`name only`, database.Filter{}, []string{`c`, `b`, `a`}},
		{`status list`, database.Filter{`status`: `NEW,RUNNING`}, []string{`b`, `a`}},
		{`username`, database.Filter{`username`: `bob`}, []string{`b`}},
		{`one tag`, database.Filter{`tags`: `t1`}, []string{`b`, `a`}},
		{`all tags must match`, database.Filter{`tags`: `t1,t2`}, []string{`a`}},
		{`command`, database.Filter{`command`: f.command}, []string{`c`, `b`, `a`}},
		{`cluster`, database.Filter{`cluster`: f.cluster}, []string{`c`, `b`, `a`}},
		{`other command`, database.Filter{`command`: uniqueID(`none`)}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if ids, _ := listJobIDs(t, f.h, prefix, tt.filter); !reflect.DeepEqual(ids, tt.want) {
				t.Errorf("got %v, want %v", ids, tt.want)
			}
		})
	}
}

// TestJobListPaging walks every page for each sort and checks that every job is listed exactly
// once, in order. created_at is set so that rows tie on it, which the system_job_id tiebreaker
// must resolve across page boundaries.
func TestJobListPaging(t *testing.T) {
	f := newJobFixture(t)
	prefix := uniqueID(`pg`)

	type row struct {
		id        string
		systemID  int64
		createdAt int
	}
	var rows []row
	for i, createdAt := range []int{100, 100, 100, 200, 200, 300, 300} {
		id := string(rune('a' + i))
		j := f.insert(t, f.newJob(prefix+`-`+id, jobStatus.New, `alice`))
		rows = append(rows, row{id: id, systemID: j.SystemID, createdAt: createdAt})
	}
	sess, err := f.h.Database.NewSession(false)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	for _, r := range rows {
		if _, err := sess.Exec(`update jobs set created_at = $1 where system_job_id = $2`, r.createdAt, r.systemID); err != nil {
			t.Fatal(err)
		}
	}

	// expected order: sort key, then system_job_id in the same direction
	order := func(key func(row) int64, desc bool) []string {
		s := slices.Clone(rows)
		slices.SortFunc(s, func(a, b row) int {
			c := key(a) - key(b)
			if c == 0 {
				c = a.systemID - b.systemID
			}
			if desc {
				c = -c
			}
			return int(c)
		})
		var ids []string
		for _, r := range s {
			ids = append(ids, r.id)
		}
		return ids
	}
	bySystemID := func(r row) int64 { return r.systemID }
	byCreatedAt := func(r row) int64 { return int64(r.createdAt) }
	byID := func(r row) int64 { return int64(r.id[0]) } // ids are single letters, so this orders them

	tests := []struct {
		name    string
		orderBy string
		asc     bool
		want    []string
	}{
		{`default`, ``, false, order(bySystemID, true)},
		{`default asc`, ``, true, order(bySystemID, false)},
		{`id desc`, `id`, false, order(byID, true)},
		{`id asc`, `id`, true, order(byID, false)},
		{`created_at desc`, `created_at`, false, order(byCreatedAt, true)},
		{`created_at asc`, `created_at`, true, order(byCreatedAt, false)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []string
			cursor := ``
			for page := 0; ; page++ {
				if page == len(rows) {
					t.Fatalf("still paging after %d pages: %v", page, got)
				}
				filter := database.Filter{`limit`: `3`, `order_by`: tt.orderBy}
				if tt.asc {
					filter[`direction`] = `asc`
				}
				if cursor != `` {
					filter[`cursor`] = cursor
				}
				ids, rs := listJobIDs(t, f.h, prefix, filter)
				got = append(got, ids...)
				if !rs.HasMore {
					if rs.NextCursor != `` {
						t.Errorf("last page has a cursor: %q", rs.NextCursor)
					}
					break
				}
				cursor = rs.NextCursor
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestJobStatuses(t *testing.T) {
	h := newDAL(t)

	res, err := h.getJobStatuses(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}

	want := []any{`ACCEPTED`, `CANCELED`, `CANCELING`, `FAILED`, `KILLED`, `NEW`, `RUNNING`, `SUCCEEDED`}
	if !reflect.DeepEqual(res, want) {
		t.Errorf("got %v, want %v", res, want)
	}
}
