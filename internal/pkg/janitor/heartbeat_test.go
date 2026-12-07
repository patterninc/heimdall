package janitor

import (
	"testing"
	"time"

	"github.com/patterninc/heimdall/internal/pkg/database"
	"github.com/patterninc/heimdall/pkg/object/job"
	"github.com/patterninc/heimdall/test/pkg/testdb"
)

// The janitor heartbeats only the claims it still holds. If it stalled past stale_job and another
// janitor took a job over, refreshing that job would keep the successor's claim alive for it,
// even after the successor died. An agent's RUN claim under the same name isn't the janitor's either.
func TestHeartbeatRefreshesOnlyOwnCleanupClaims(t *testing.T) {

	db := testdb.Open(t)
	j := &Janitor{db: db, agentName: thisJanitor}
	base := -time.Now().UnixMicro() // ids no real job or other run uses

	tests := []struct {
		name      string
		holder    string
		routine   int // 1 RUN, 2 CLEANUP
		wantFresh bool
	}{
		{`its own CLEANUP claim`, thisJanitor, routineCleanup, true},
		{`a claim another janitor took over`, otherJanitor, routineCleanup, false},
		{`a RUN claim under the same agent name`, thisJanitor, routineRun, false},
	}

	jobs := make([]*reapJob, 0, len(tests))
	for i, tt := range tests {
		id := base - int64(i)
		commitClaim(t, db, id, tt.holder, tt.routine)
		jb := &reapJob{Job: &job.Job{}}
		jb.SystemID = id
		jobs = append(jobs, jb)
	}

	j.heartbeatOnce(jobs)

	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if fresh := heartbeatIsFresh(t, db, base-int64(i)); fresh != tt.wantFresh {
				t.Errorf("heartbeat refreshed: %v, want %v", fresh, tt.wantFresh)
			}
		})
	}

}

// commitClaim commits an active_jobs row with a minute-old heartbeat, deleted when the test ends.
func commitClaim(t *testing.T, db *database.Database, systemJobID int64, holder string, routine int) {
	t.Helper()

	sess, err := db.NewSession(false)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	mustExec(t, sess, `insert into active_jobs (system_job_id, agent_name, last_heartbeat, routine_type_id, attempt_count) values ($1, $2, extract(epoch from now())::int - 60, $3, 1)`, systemJobID, holder, routine)

	t.Cleanup(func() {
		sess, err := db.NewSession(false)
		if err != nil {
			t.Error(err)
			return
		}
		defer sess.Close()
		if _, err := sess.Exec(`delete from active_jobs where system_job_id = $1`, systemJobID); err != nil {
			t.Error(err)
		}
	})
}

func heartbeatIsFresh(t *testing.T, db *database.Database, systemJobID int64) bool {
	t.Helper()

	sess, err := db.NewSession(false)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	row, err := sess.QueryRow(`select last_heartbeat > extract(epoch from now())::int - 30 from active_jobs where system_job_id = $1`, systemJobID)
	if err != nil {
		t.Fatal(err)
	}
	var fresh bool
	if err := row.Scan(&fresh); err != nil {
		t.Fatal(err)
	}
	return fresh
}
