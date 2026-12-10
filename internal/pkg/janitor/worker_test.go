package janitor

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/job"
	jobStatus "github.com/patterninc/heimdall/pkg/object/job/status"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// fakeJobs is a job store that hands the janitor fixed candidates and records what it is asked.
type fakeJobs struct {
	mu         sync.Mutex
	candidates []plugin.CleanupCandidate
	decisions  map[int64]plugin.CleanupDecision
	request    plugin.CleanupRequest
	heartbeats [][]int64
	finalized  []int64
	before     time.Time
	deletes    int
}

// ClaimForCleanup claims, releases or ends each candidate as Decide says, as a store would.
func (f *fakeJobs) ClaimForCleanup(_ context.Context, req plugin.CleanupRequest) (*plugin.CleanupClaims, error) {
	f.request = req
	f.decisions = map[int64]plugin.CleanupDecision{}
	claims := &plugin.CleanupClaims{Found: len(f.candidates) > 0}
	for _, c := range f.candidates {
		d := req.Decide(c)
		f.decisions[c.Job.SystemID] = d
		switch d {
		case plugin.Claim:
			claims.Claimed = append(claims.Claimed, c.Job)
		case plugin.End:
			claims.Ended = append(claims.Ended, c.Job)
		}
	}
	return claims, nil
}

func (f *fakeJobs) HeartbeatCleanup(_ context.Context, _ string, ids []int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.heartbeats = append(f.heartbeats, ids)
	return nil
}

func (f *fakeJobs) FinalizeCleanup(_ context.Context, _ string, ids []int64) error {
	f.finalized = ids
	return nil
}

func (f *fakeJobs) DeleteFinished(_ context.Context, before time.Time) error {
	f.before = before
	f.deletes++
	return nil
}

func candidate(id int64, command string, status jobStatus.Status, cleaning bool, attempts int) plugin.CleanupCandidate {
	jb := &job.Job{CommandID: command, Status: status}
	jb.SystemID = id
	return plugin.CleanupCandidate{Job: jb, Cleaning: cleaning, Attempts: attempts}
}

// TestWorkerFinalizesOnlyCleanedJobs: the worker asks the store for a batch with its settings and
// policy, runs Cleanup for the jobs it claimed, and finalizes only the ones whose Cleanup succeeded.
func TestWorkerFinalizesOnlyCleanedJobs(t *testing.T) {

	jobs := &fakeJobs{candidates: []plugin.CleanupCandidate{
		candidate(1, `plain`, jobStatus.Running, false, 0),     // claimed, cleaned
		candidate(2, `failing`, jobStatus.Running, true, 1),    // claimed, Cleanup fails
		candidate(3, `resumable`, jobStatus.Running, false, 0), // released
		candidate(4, `plain`, jobStatus.Canceling, true, 3),    // ended, out of attempts
	}}
	j := &Janitor{
		jobs: jobs, agentName: thisJanitor, StaleJob: 45, AWOLTimeout: 3600, CleanupAttempts: 3,
		commandHandlers: map[string]plugin.Handler{`plain`: handler{}, `failing`: failingCleanup{}, `resumable`: resumer{}},
	}

	if !j.worker() {
		t.Fatal("worker found no jobs")
	}

	r := jobs.request
	if r.Agent != thisJanitor || r.Limit != defaultJobLimit || r.StaleAfter != 45*time.Second || r.AWOLAfter != time.Hour {
		t.Errorf("request %+v, want this janitor, limit %d, 45s, 1h", r, defaultJobLimit)
	}
	want := map[int64]plugin.CleanupDecision{1: plugin.Claim, 2: plugin.Claim, 3: plugin.Release, 4: plugin.End}
	if !reflect.DeepEqual(jobs.decisions, want) {
		t.Errorf("decisions %v, want %v", jobs.decisions, want)
	}
	if !reflect.DeepEqual(jobs.finalized, []int64{1}) {
		t.Errorf("finalized %v, want [1]", jobs.finalized)
	}

}

// TestWorkerFindsNothing reports an empty batch, so the janitor sleeps.
func TestWorkerFindsNothing(t *testing.T) {
	j := &Janitor{jobs: &fakeJobs{}, agentName: thisJanitor}
	if j.worker() {
		t.Error("worker found jobs in an empty batch")
	}
}

// slowCleanup is a command plugin whose Cleanup takes a while.
type slowCleanup struct {
	handler
	d time.Duration
}

func (s slowCleanup) Cleanup(context.Context, string, *cluster.Cluster) error {
	time.Sleep(s.d)
	return nil
}

// TestWorkerHeartbeatsWhileCleaning keeps the claims fresh while Cleanup runs.
func TestWorkerHeartbeatsWhileCleaning(t *testing.T) {
	jobs := &fakeJobs{candidates: []plugin.CleanupCandidate{candidate(7, `slow`, jobStatus.Running, false, 0)}}
	j := &Janitor{jobs: jobs, agentName: thisJanitor, Keepalive: 1, CleanupAttempts: 3,
		commandHandlers: map[string]plugin.Handler{`slow`: slowCleanup{d: 1500 * time.Millisecond}}}

	j.worker()

	jobs.mu.Lock()
	defer jobs.mu.Unlock()
	if len(jobs.heartbeats) == 0 || !reflect.DeepEqual(jobs.heartbeats[0], []int64{7}) {
		t.Errorf("heartbeats %v, want job 7 refreshed while Cleanup ran", jobs.heartbeats)
	}
}

// TestCleanupFinishedJobs deletes finished jobs older than the retention, and none when there is
// no retention.
func TestCleanupFinishedJobs(t *testing.T) {

	for _, days := range []int{0, -1} {
		jobs := &fakeJobs{}
		if err := (&Janitor{jobs: jobs, FinishedJobRetentionDays: days}).cleanupFinishedJobs(); err != nil {
			t.Fatal(err)
		}
		if jobs.deletes != 0 {
			t.Errorf("retention %d days deleted jobs", days)
		}
	}

	jobs := &fakeJobs{}
	if err := (&Janitor{jobs: jobs, FinishedJobRetentionDays: 30}).cleanupFinishedJobs(); err != nil {
		t.Fatal(err)
	}
	if want := time.Now().AddDate(0, 0, -30); jobs.before.Sub(want).Abs() > time.Minute {
		t.Errorf("deleted jobs finished before %v, want about %v", jobs.before, want)
	}

}

// fakeCatalog is a command or cluster store that records the purges the janitor asks for.
type fakeCatalog struct {
	before []time.Time
	err    error
}

func (f *fakeCatalog) PurgeDeleted(_ context.Context, before time.Time) error {
	f.before = append(f.before, before)
	return f.err
}

// TestPurgeDeletedCatalog purges commands and clusters DELETED for longer than the grace period.
// A failing store doesn't stop the other one, and its error is reported.
func TestPurgeDeletedCatalog(t *testing.T) {

	boom := errors.New(`boom`)
	commands, clusters := &fakeCatalog{err: boom}, &fakeCatalog{}
	err := (&Janitor{catalogs: []catalogStore{commands, clusters}}).purgeDeletedCatalog()
	if !errors.Is(err, boom) {
		t.Errorf("got error %v, want %v", err, boom)
	}

	want := time.Now().Add(-deletedGrace)
	for name, f := range map[string]*fakeCatalog{`commands`: commands, `clusters`: clusters} {
		if len(f.before) != 1 || f.before[0].Sub(want).Abs() > time.Minute {
			t.Errorf("%s purged before %v, want once, about %v", name, f.before, want)
		}
	}

}
