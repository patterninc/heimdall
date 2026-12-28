// Package storetest is the conformance suite for store plugins: every behaviour heimdall relies on
// from a plugin.Storer, tested through the interface. A store runs it from its own tests:
//
//	func TestConformance(t *testing.T) {
//		storetest.Run(t, func(t *testing.T) (plugin.Storer, storetest.Fixtures) {
//			db := openTestDatabase(t)
//			return New(db), fixtures{db}
//		})
//	}
//
// Fixtures is what the suite needs and the interface doesn't offer: reading and setting a job's
// queue entry and timestamps, and holding a job's lock. Each store implements it against its own
// schema.
//
// Stores share one database across a test binary, so the suite uses ids no other test uses, and
// tests of things that act on every job (claiming, cleanup) only look at their own jobs. Every job
// a case inserts leaves the queue when the (sub)test that inserted it ends, so no case finds
// another's jobs queued, however long the suite runs.
package storetest

import (
	"fmt"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/babourine/x/pkg/set"

	jobStatus "github.com/patterninc/heimdall/pkg/object/job/status"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// Open returns a store to test and its fixtures, both on the same database. It may skip the test
// when no database is configured.
type Open func(t *testing.T) (plugin.Storer, Fixtures)

// Fixtures sets up and inspects state the store interface has no method for. Implementations fail
// t on any error.
type Fixtures interface {
	// Lease returns a job's queue entry.
	Lease(t *testing.T, systemJobID int64) Lease
	// SetLease puts a queued job's entry in l's state. NoLease takes the job off the queue, and
	// does nothing for a job that isn't queued or no longer exists: the suite takes every job it
	// inserted off the queue when its test ends, finished or not. The suite also calls it from a
	// CleanupRequest's Decide, as another janitor or agent taking the job between the pick and the
	// claim, for a CANCELING job no agent holds.
	SetLease(t *testing.T, systemJobID int64, l Lease)
	// LockJob takes the lock a janitor takes on a job before it changes who holds the job, and
	// returns while holding it. changeLease waits until another caller is blocked on that lock
	// (failing t if none is, within a few seconds), puts the job's entry in l's state, as SetLease
	// does, and releases the lock. If changeLease is never called, the lock is released when the
	// test ends.
	LockJob(t *testing.T, systemJobID int64) (changeLease func(l Lease))
	// SetCreatedAt changes when a job was submitted.
	SetCreatedAt(t *testing.T, systemJobID int64, at time.Time)
	// SetUpdated changes a job's status and when it last changed.
	SetUpdated(t *testing.T, systemJobID int64, s jobStatus.Status, at time.Time)
}

// LeaseState is the state of a job's queue entry.
type LeaseState string

const (
	NoLease   LeaseState = `no lease`  // not queued
	Unclaimed LeaseState = `unclaimed` // queued, never claimed: no agent and no heartbeat
	Claimed   LeaseState = `claimed`   // an agent runs the job
	Released  LeaseState = `released`  // no agent; the heartbeat kept from the agent that lost it
	Cleaning  LeaseState = `cleaning`  // a janitor holds the job for cleanup
)

// Lease is a job's queue entry. Agent is set for Claimed and Cleaning, Attempts (cleanup attempts)
// for Cleaning. HeartbeatAge is how long ago the holder last checked in; zero when there's no
// heartbeat.
type Lease struct {
	State        LeaseState
	Agent        string
	Attempts     int
	HeartbeatAge time.Duration
}

// suite runs the tests against one store.
type suite struct {
	open Open

	mu       sync.Mutex
	inserted []int64 // system id of every job a case inserted, for testNothingLeftQueued
}

func (st *suite) store(t *testing.T) plugin.Storer {
	t.Helper()
	s, _ := st.open(t)
	return s
}

// Run runs the conformance suite against the store open returns.
func Run(t *testing.T, open Open) {

	st := &suite{open: open}

	tests := []struct {
		name string
		test func(*testing.T)
	}{
		// catalog: the two stores mirror each other
		{`CommandReconcile`, st.testCommandReconcile},
		{`CommandReconcileKeepsStatus`, st.testCommandReconcileKeepsStatus},
		{`CommandReconcileMarksDeleted`, st.testCommandReconcileMarksDeleted},
		{`CommandStatuses`, st.testCommandStatuses},
		{`CommandContextKeepsSecrets`, st.testCommandContextKeepsSecrets},
		{`CommandSetStatus`, st.testCommandSetStatus},
		{`CommandUnknownID`, st.testCommandUnknownID},
		{`CommandList`, st.testCommandList},
		{`CommandListIsComplete`, st.testCommandListIsComplete},
		{`ClusterReconcile`, st.testClusterReconcile},
		{`ClusterReconcileKeepsStatus`, st.testClusterReconcileKeepsStatus},
		{`ClusterReconcileMarksDeleted`, st.testClusterReconcileMarksDeleted},
		{`ClusterStatuses`, st.testClusterStatuses},
		{`CatalogReconcileKeepsInUse`, st.testCatalogReconcileKeepsInUse},
		{`CatalogPurgeDeleted`, st.testCatalogPurgeDeleted},
		{`ClusterContextKeepsSecrets`, st.testClusterContextKeepsSecrets},
		{`ClusterSetStatus`, st.testClusterSetStatus},
		{`ClusterUnknownID`, st.testClusterUnknownID},
		{`ClusterList`, st.testClusterList},
		{`ClusterListIsComplete`, st.testClusterListIsComplete},

		// jobs, as the API sees them
		{`JobInsert`, st.testJobInsert},
		{`JobInsertOnlyWhenActive`, st.testJobInsertOnlyWhenActive},
		{`JobGetStatus`, st.testJobGetStatus},
		{`JobCancel`, st.testJobCancel},
		{`JobUnknownID`, st.testJobUnknownID},
		{`JobList`, st.testJobList},
		{`JobListPaging`, st.testJobListPaging},
		{`JobListLimit`, st.testJobListLimit},
		{`JobListCapsThePage`, st.testJobListCapsThePage},
		{`JobListInvalidCursor`, st.testJobListInvalidCursor},
		{`JobErrorCut`, st.testJobErrorCut},

		// the queue
		{`JobClaim`, st.testJobClaim},
		{`JobClaimLimit`, st.testJobClaimLimit},
		{`JobSetRunning`, st.testJobSetRunning},
		{`JobFinish`, st.testJobFinish},
		{`JobFinishCanceling`, st.testJobFinishCanceling},
		{`JobFinishWithoutClaim`, st.testJobFinishWithoutClaim},
		{`JobSetRunningWithoutClaim`, st.testJobSetRunningWithoutClaim},
		{`JobKeepalive`, st.testJobKeepalive},
		{`JobCanceledBeforeRunning`, st.testJobCanceledBeforeRunning},
		{`JobEndedByJanitor`, st.testJobEndedByJanitor},
		{`SyncJobInsertedOnlyWhenFinal`, st.testSyncJobInsertedOnlyWhenFinal},
		{`QueueInvariant`, st.testQueueInvariant},
		{`LeaseChecksSeeTheJanitorsChange`, st.testLeaseChecksSeeTheJanitorsChange},

		// the janitor
		{`ClaimForCleanup`, st.testClaimForCleanup},
		{`ClaimForCleanupFindsNothing`, st.testClaimForCleanupFindsNothing},
		{`ClaimForCleanupSkipsJobsTakenMeanwhile`, st.testClaimForCleanupSkipsJobsTakenMeanwhile},
		{`HeartbeatCleanup`, st.testHeartbeatCleanup},
		{`FinalizeCleanup`, st.testFinalizeCleanup},
		{`DeleteFinished`, st.testDeleteFinished},

		// last: checks what every case above left behind
		{`NothingLeftQueued`, st.testNothingLeftQueued},
	}
	for _, tt := range tests {
		t.Run(tt.name, tt.test)
	}

}

// catalogListSize is how many commands or clusters a list test reconciles: more than a page of
// jobs, so a store that pages its catalog lists fails it.
const catalogListSize = plugin.MaxJobsPage + 49

var idCounter atomic.Int64

// uniqueID returns a short id that no other test or run has used: command and cluster ids may be
// short (Postgres: varchar(32)), and the test database is shared by a whole run.
func uniqueID(prefix string) string {
	return fmt.Sprintf("%s-%s%d", prefix, strconv.FormatInt(time.Now().UnixNano(), 36), idCounter.Add(1))
}

// sorted returns a set's items in order (nil for a nil set), so sets compare with reflect.DeepEqual.
func sorted(s *set.Set[string]) []string {
	if s == nil {
		return nil
	}
	return slices.Sorted(slices.Values(s.Slice()))
}

func tags(items ...string) *set.Set[string] {
	return set.New(items)
}

// testNothingLeftQueued: every job the cases above inserted is off the queue once they've ended,
// so a case that acts on every queued job never finds another case's.
func (st *suite) testNothingLeftQueued(t *testing.T) {
	_, fx := st.open(t)
	st.mu.Lock()
	defer st.mu.Unlock()
	if len(st.inserted) == 0 {
		t.Fatal("no jobs recorded: nothing to check")
	}
	var left int
	for _, id := range st.inserted {
		if l := fx.Lease(t, id); l.State != NoLease {
			left++
			if left <= 5 {
				t.Errorf("job %d left %s", id, l.State)
			}
		}
	}
	if left > 0 {
		t.Errorf("%d of %d jobs left on the queue", left, len(st.inserted))
	}
}
