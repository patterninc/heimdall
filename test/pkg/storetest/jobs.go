package storetest

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	heimdallContext "github.com/patterninc/heimdall/pkg/context"
	"github.com/patterninc/heimdall/pkg/object"
	"github.com/patterninc/heimdall/pkg/object/job"
	jobStatus "github.com/patterninc/heimdall/pkg/object/job/status"
	"github.com/patterninc/heimdall/pkg/object/status"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// jobView is what the store keeps for a job, in a form reflect.DeepEqual can compare.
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

// jobFixture is a store with a command and a cluster for jobs to point at, and the fixtures for
// what the store has no method for.
type jobFixture struct {
	st      *suite
	jobs    plugin.JobStore // the store under test, checking the queue invariant after every call
	checked *queueChecked
	fx      Fixtures
	command string // id, which is also its name
	cluster string
}

func (st *suite) newJobFixture(t *testing.T) *jobFixture {
	t.Helper()
	s, fx := st.open(t)
	checked := newQueueChecked(t, s.Jobs(), fx)
	f := &jobFixture{st: st, jobs: checked, checked: checked, fx: fx, command: uniqueID(`cmd`), cluster: uniqueID(`cl`)}
	mustReconcileCommands(t, s.Commands(), newCommand(f.command, status.Active, `alice`, `shell`))
	mustReconcileClusters(t, s.Clusters(), newCluster(f.cluster, status.Active, `alice`))
	return f
}

// newJob builds a job as heimdall hands it to Insert: Job.Init always adds an `_id:` tag.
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

// insert stores j and returns it as Get reads it back. j leaves the queue when t ends.
func (f *jobFixture) insert(t *testing.T, j *job.Job) *job.Job {
	t.Helper()
	if err := f.jobs.Insert(context.Background(), j, f.command, f.cluster); err != nil {
		t.Fatal(err)
	}
	f.dequeueAtEnd(t, j)
	return f.get(t, j.ID)
}

// dequeueAtEnd takes a stored job off the queue when t ends, so cases that act on every queued
// job (Claim, ClaimForCleanup) never see another case's. The invariant check stops watching it
// first: a job taken off the queue before it's final would otherwise fail it.
func (f *jobFixture) dequeueAtEnd(t *testing.T, j *job.Job) {
	t.Helper()
	f.st.mu.Lock()
	f.st.inserted = append(f.st.inserted, j.SystemID)
	f.st.mu.Unlock()
	t.Cleanup(func() {
		f.checked.forget(j.SystemID)
		f.fx.SetLease(t, j.SystemID, Lease{State: NoLease})
	})
}

func (f *jobFixture) get(t *testing.T, id string) *job.Job {
	t.Helper()
	got, err := f.jobs.Get(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// want is what Get returns for j: j plus the command and cluster it was stored against.
func (f *jobFixture) want(j *job.Job) jobView {
	v := viewJob(j)
	v.CommandID, v.CommandName, v.ClusterID, v.ClusterName = f.command, f.command, f.cluster, f.cluster
	return v
}

func (f *jobFixture) isQueued(t *testing.T, systemID int64) bool {
	t.Helper()
	return f.fx.Lease(t, systemID).State != NoLease
}

// testJobInsert stores a job and reads it back with its context (secrets included), tags and
// criteria. Async jobs are also queued for an agent to claim; sync jobs aren't.
func (st *suite) testJobInsert(t *testing.T) {
	f := st.newJobFixture(t)

	for _, isSync := range []bool{false, true} {
		name := map[bool]string{false: `async`, true: `sync`}[isSync]
		t.Run(name, func(t *testing.T) {
			// heimdall stores a sync job only once it has ended
			s := map[bool]jobStatus.Status{false: jobStatus.New, true: jobStatus.Succeeded}[isSync]
			j := f.newJob(uniqueID(`job`), s, `alice`, `a`, `b`)
			j.IsSync, j.StoreResultSync = isSync, true
			j.Context = &heimdallContext.Context{`password`: `s3cret`, `nested`: map[string]any{`token`: `t0k`}}

			if err := f.jobs.Insert(context.Background(), j, f.command, f.cluster); err != nil {
				t.Fatal(err)
			}
			f.dequeueAtEnd(t, j)
			got := f.get(t, j.ID)
			if !reflect.DeepEqual(viewJob(got), f.want(j)) {
				t.Errorf("got %+v, want %+v", viewJob(got), f.want(j))
			}
			if j.SystemID == 0 || j.SystemID != got.SystemID {
				t.Errorf("insert set system id %d, want the stored row's %d", j.SystemID, got.SystemID)
			}
			if queued := f.isQueued(t, got.SystemID); queued == isSync {
				t.Errorf("queued: %v, want %v", queued, !isSync)
			}
		})
	}
}

// testJobInsertOnlyWhenActive: an async job is queued only for an active command and cluster, the
// only ones jobs are routed to. A sync job has already run, so it's recorded whatever their status.
func (st *suite) testJobInsertOnlyWhenActive(t *testing.T) {
	ctx := context.Background()

	for _, k := range catalogKinds {
		t.Run(k.name, func(t *testing.T) {
			f := st.newJobFixture(t)
			s := st.store(t)

			mustNil(t, k.setStatus(ctx, s, k.fixtureID(f), status.Inactive))
			mustNil(t, k.setStatus(ctx, s, k.fixtureID(f), status.Active))
			f.insert(t, f.newJob(uniqueID(`async`), jobStatus.New, `alice`)) // active again

			mustNil(t, k.setStatus(ctx, s, k.fixtureID(f), status.Inactive))
			f.wantOnlySyncStored(t, `inactive`)

			mustNil(t, k.reconcile(ctx, s, uniqueID(k.name[:2]))) // the fixture's becomes DELETED
			wantStatus(t, k, s, k.fixtureID(f), status.Deleted, nil)
			f.wantOnlySyncStored(t, `deleted`)
		})
	}

	t.Run(`unknown command`, func(t *testing.T) {
		f := st.newJobFixture(t)
		f.wantInsertRefused(t, uniqueID(`missing`), f.cluster)
	})
	t.Run(`unknown cluster`, func(t *testing.T) {
		f := st.newJobFixture(t)
		f.wantInsertRefused(t, f.command, uniqueID(`missing`))
	})
}

// wantOnlySyncStored checks that the fixture's command and cluster take a sync job but no async one.
func (f *jobFixture) wantOnlySyncStored(t *testing.T, when string) {
	t.Helper()
	f.wantInsertRefused(t, f.command, f.cluster)
	j := f.newJob(uniqueID(`sync`), jobStatus.Succeeded, `alice`)
	j.IsSync = true
	if got := f.insert(t, j); !reflect.DeepEqual(viewJob(got), f.want(j)) {
		t.Errorf("%s: sync job: got %+v, want %+v", when, viewJob(got), f.want(j))
	}
}

// wantInsertRefused checks that Insert returns ErrNotFound for an async job and stores nothing.
func (f *jobFixture) wantInsertRefused(t *testing.T, commandID, clusterID string) {
	t.Helper()
	j := f.newJob(uniqueID(`async`), jobStatus.New, `alice`)
	err := f.jobs.Insert(context.Background(), j, commandID, clusterID)
	if err == nil {
		f.dequeueAtEnd(t, j)
	}
	if !errors.Is(err, plugin.ErrNotFound) {
		t.Errorf("insert: got %v, want %v", err, plugin.ErrNotFound)
	}
	if _, err := f.jobs.Get(context.Background(), j.ID); !errors.Is(err, plugin.ErrNotFound) {
		t.Errorf("get after a refused insert: got %v, want %v", err, plugin.ErrNotFound)
	}
}

// testJobGetStatus reads only a job's status, error, update time and owner.
func (st *suite) testJobGetStatus(t *testing.T) {
	f := st.newJobFixture(t)

	j := f.insert(t, f.newJob(uniqueID(`job`), jobStatus.Running, `alice`))
	got, err := f.jobs.GetStatus(context.Background(), j.ID)
	if err != nil {
		t.Fatal(err)
	}

	want := &job.Job{Object: object.Object{User: `alice`, UpdatedAt: j.UpdatedAt}, Status: jobStatus.Running}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

// testJobCancel moves unfinished jobs to CANCELING and records who asked. Finished jobs are
// left as they are, and Cancel reports that nothing changed.
func (st *suite) testJobCancel(t *testing.T) {
	f := st.newJobFixture(t)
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

			canceled, err := f.jobs.Cancel(ctx, j.ID, `carol`)
			if err != nil {
				t.Fatal(err)
			}
			if canceled != tt.cancelable {
				t.Errorf("canceled %v, want %v", canceled, tt.cancelable)
			}

			want := viewJob(j)
			if tt.cancelable {
				want.Status, want.CanceledBy = jobStatus.Canceling, `carol`
			}
			if got := viewJob(f.get(t, j.ID)); !reflect.DeepEqual(got, want) {
				t.Errorf("after cancel: got %+v, want %+v", got, want)
			}
		})
	}
}

func (st *suite) testJobUnknownID(t *testing.T) {
	s := st.store(t).Jobs()
	ctx := context.Background()
	id := uniqueID(`missing`)

	if _, err := s.Get(ctx, id); !errors.Is(err, plugin.ErrNotFound) {
		t.Errorf("get: got error %v, want %v", err, plugin.ErrNotFound)
	}
	if _, err := s.GetStatus(ctx, id); !errors.Is(err, plugin.ErrNotFound) {
		t.Errorf("get status: got error %v, want %v", err, plugin.ErrNotFound)
	}
	if canceled, err := s.Cancel(ctx, id, `bob`); canceled || err != nil {
		t.Errorf("cancel: got %v, %v; want false, nil", canceled, err)
	}
}

// listJobIDs lists the jobs under prefix and returns their ids without it, and the page.
func listJobIDs(t *testing.T, s plugin.JobStore, prefix string, q plugin.JobsQuery) ([]string, *plugin.JobsPage) {
	t.Helper()
	q.Name = prefix + `-%`
	page, err := s.List(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, j := range page.Jobs {
		ids = append(ids, strings.TrimPrefix(j.ID, prefix+`-`))
	}
	return ids, page
}

// testJobList lists three jobs under a prefix no other test uses. Results are newest first and
// carry their details. Tag filters must all match (AND).
func (st *suite) testJobList(t *testing.T) {
	f := st.newJobFixture(t)
	prefix := uniqueID(`ls`)

	created := map[string]*job.Job{}
	for _, j := range []*job.Job{
		f.newJob(prefix+`-a`, jobStatus.New, `alice`, `t1`, `t2`),
		f.newJob(prefix+`-b`, jobStatus.Running, `bob`, `t1`),
		f.newJob(prefix+`-c`, jobStatus.Succeeded, `alice`, `t2`),
	} {
		created[j.ID] = f.insert(t, j)
	}

	tests := []struct {
		name  string
		query plugin.JobsQuery
		want  []string // newest first
	}{
		{`name only`, plugin.JobsQuery{}, []string{`c`, `b`, `a`}},
		{`id`, plugin.JobsQuery{ID: prefix + `-b`}, []string{`b`}},
		{`version`, plugin.JobsQuery{Version: `2`}, nil},
		{`statuses`, plugin.JobsQuery{Statuses: []jobStatus.Status{jobStatus.New, jobStatus.Running}}, []string{`b`, `a`}},
		{`user`, plugin.JobsQuery{User: `bob`}, []string{`b`}},
		{`one tag`, plugin.JobsQuery{Tags: []string{`t1`}}, []string{`b`, `a`}},
		{`all tags must match`, plugin.JobsQuery{Tags: []string{`t1`, `t2`}}, []string{`a`}},
		{`a tag twice`, plugin.JobsQuery{Tags: []string{`t2`, `t2`}}, []string{`c`, `a`}},
		{`command`, plugin.JobsQuery{Command: f.command}, []string{`c`, `b`, `a`}},
		{`cluster`, plugin.JobsQuery{Cluster: f.cluster}, []string{`c`, `b`, `a`}},
		{`other command`, plugin.JobsQuery{Command: uniqueID(`none`)}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ids, page := listJobIDs(t, f.jobs, prefix, tt.query)
			if !reflect.DeepEqual(ids, tt.want) {
				t.Errorf("got %v, want %v", ids, tt.want)
			}
			if page.Next != `` {
				t.Errorf("one page, but a cursor: %q", page.Next)
			}
			for _, j := range page.Jobs {
				if want := created[j.ID]; !reflect.DeepEqual(viewJob(j), viewJob(want)) {
					t.Errorf("listed %+v, want %+v", viewJob(j), viewJob(want))
				}
			}
		})
	}
}

// testJobListPaging walks every page for each sort and checks that every job is listed exactly
// once, in order. created_at is set so that rows tie on it, which the system_job_id tiebreaker
// must resolve across page boundaries.
func (st *suite) testJobListPaging(t *testing.T) {
	f := st.newJobFixture(t)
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
		f.fx.SetCreatedAt(t, j.SystemID, time.Unix(int64(createdAt), 0))
		rows = append(rows, row{id: id, systemID: j.SystemID, createdAt: createdAt})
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
		orderBy plugin.JobsOrder
		asc     bool
		want    []string
	}{
		{`submitted desc`, plugin.OrderBySubmitted, false, order(bySystemID, true)},
		{`submitted asc`, plugin.OrderBySubmitted, true, order(bySystemID, false)},
		{`id desc`, plugin.OrderByID, false, order(byID, true)},
		{`id asc`, plugin.OrderByID, true, order(byID, false)},
		{`created_at desc`, plugin.OrderByCreated, false, order(byCreatedAt, true)},
		{`created_at asc`, plugin.OrderByCreated, true, order(byCreatedAt, false)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []string
			cursor := ``
			for page := 0; ; page++ {
				if page == len(rows) {
					t.Fatalf("still paging after %d pages: %v", page, got)
				}
				ids, p := listJobIDs(t, f.jobs, prefix, plugin.JobsQuery{Limit: 3, OrderBy: tt.orderBy, Ascending: tt.asc, Cursor: cursor})
				got = append(got, ids...)
				if p.Next == `` {
					break
				}
				cursor = p.Next
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

// testJobListLimit: a page holds no more jobs than the query's limit, and says there's more.
func (st *suite) testJobListLimit(t *testing.T) {
	f := st.newJobFixture(t)
	prefix := uniqueID(`lim`)
	for i := range 3 {
		j := f.newJob(fmt.Sprintf("%s-%03d", prefix, i), jobStatus.New, `alice`)
		if err := f.jobs.Insert(context.Background(), j, f.command, f.cluster); err != nil {
			t.Fatal(err)
		}
		f.dequeueAtEnd(t, j)
	}

	ids, page := listJobIDs(t, f.jobs, prefix, plugin.JobsQuery{Limit: 2})
	if len(ids) != 2 || page.Next == `` {
		t.Errorf("limit 2 of 3 jobs: %d jobs, next %q; want 2 and a cursor", len(ids), page.Next)
	}
}

// testJobListCapsThePage: a page holds at most plugin.MaxJobsPage jobs, whatever the query's limit,
// and that many when it names none.
func (st *suite) testJobListCapsThePage(t *testing.T) {
	f := st.newJobFixture(t)
	prefix := uniqueID(`cap`)
	for i := range plugin.MaxJobsPage + 1 {
		j := f.newJob(fmt.Sprintf("%s-%03d", prefix, i), jobStatus.New, `alice`)
		if err := f.jobs.Insert(context.Background(), j, f.command, f.cluster); err != nil {
			t.Fatal(err)
		}
		f.dequeueAtEnd(t, j)
	}

	for _, limit := range []int{0, -1, plugin.MaxJobsPage + 50} {
		ids, page := listJobIDs(t, f.jobs, prefix, plugin.JobsQuery{Limit: limit})
		if len(ids) != plugin.MaxJobsPage || page.Next == `` {
			t.Errorf("limit %d: %d jobs, next %q; want %d and a cursor", limit, len(ids), page.Next, plugin.MaxJobsPage)
		}
	}
}

func (st *suite) testJobListInvalidCursor(t *testing.T) {
	s := st.store(t).Jobs()
	_, err := s.List(context.Background(), plugin.JobsQuery{Cursor: `not a cursor`})
	if !errors.Is(err, plugin.ErrInvalidCursor) {
		t.Errorf("got error %v, want %v", err, plugin.ErrInvalidCursor)
	}
}

// testJobErrorCut: every write that stores a job's error cuts it to plugin.MaxJobErrorLength
// characters rather than fail. The cut counts characters, not bytes.
func (st *suite) testJobErrorCut(t *testing.T) {
	f := st.newJobFixture(t)
	ctx := context.Background()

	// the cut falls right after a two-byte character
	long := strings.Repeat(`e`, plugin.MaxJobErrorLength-1) + strings.Repeat(`é`, 500)
	want := strings.Repeat(`e`, plugin.MaxJobErrorLength-1) + `é`

	tests := []struct {
		name  string
		write func(t *testing.T) *job.Job // stores a job with the long error and returns it
	}{
		{`Insert of an ended sync job`, func(t *testing.T) *job.Job {
			j := f.newJob(uniqueID(`job`), jobStatus.Failed, `alice`)
			j.IsSync, j.Error = true, long
			return f.insert(t, j)
		}},
		{`Finish with a final status`, func(t *testing.T) *job.Job {
			j := f.insert(t, f.newJob(uniqueID(`job`), jobStatus.Running, `alice`))
			f.setLease(t, j.SystemID, Claimed, `agent-a`, 5, 0)
			j.Status, j.Error = jobStatus.Failed, long
			if err := f.jobs.Finish(ctx, `agent-a`, j); err != nil {
				t.Fatal(err)
			}
			return j
		}},
		{`Finish as CANCELING`, func(t *testing.T) *job.Job {
			j := f.insert(t, f.newJob(uniqueID(`job`), jobStatus.Running, `alice`))
			f.setLease(t, j.SystemID, Claimed, `agent-a`, 5, 0)
			j.Status, j.Error = jobStatus.Canceling, long
			if err := f.jobs.Finish(ctx, `agent-a`, j); err != nil {
				t.Fatal(err)
			}
			return j
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			j := tt.write(t)
			if got := f.get(t, j.ID).Error; got != want {
				t.Errorf("error of %d characters ending %q, want %d ending %q",
					utf8.RuneCountInString(got), lastRunes(got, 2), plugin.MaxJobErrorLength, lastRunes(want, 2))
			}
		})
	}
}

// lastRunes returns the last n characters of s.
func lastRunes(s string, n int) string {
	r := []rune(s)
	return string(r[max(0, len(r)-n):])
}
