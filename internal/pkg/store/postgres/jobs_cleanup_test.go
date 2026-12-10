package postgres

import (
	"testing"
	"time"

	"github.com/patterninc/heimdall/test/pkg/testdb"
)

const (
	thisJanitor = `janitor-this`
	staleAfter  = 45 * time.Second
)

// The janitor claims a job only if nobody holds it: no row, a row no agent holds, or a stale one.
// Two janitors can pick the same job when one commits its claim between the other's snapshot and
// its claim; the second must then leave the job alone rather than overwrite a fresh claim, or both
// run Cleanup and use up an attempt.
func TestClaimTakesOnlyUnheldJobs(t *testing.T) {

	sess, err := (&Database{ConnectionString: testdb.DSN(t)}).NewSession(true) // rolled back on Close
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	base := -time.Now().UnixMicro() // ids no real job or other run uses

	tests := []struct {
		name         string
		row          string // insert for the job's active_jobs row; `` for none
		wantClaimed  bool
		wantAttempts int // when claimed
	}{
		{`no row`, ``, true, 1},
		{`released by its agent`, `insert into active_jobs (system_job_id, last_heartbeat) values ($1, extract(epoch from now())::int - 60)`, true, 1},
		{`stale agent`, `insert into active_jobs (system_job_id, agent_name, last_heartbeat) values ($1, 'agent', extract(epoch from now())::int - 60)`, true, 1},
		{`stale cleanup by another janitor`, `insert into active_jobs (system_job_id, agent_name, last_heartbeat, routine_type_id, attempt_count) values ($1, 'other', extract(epoch from now())::int - 60, 2, 1)`, true, 2},
		{`fresh cleanup by another janitor`, `insert into active_jobs (system_job_id, agent_name, last_heartbeat, routine_type_id, attempt_count) values ($1, 'other', extract(epoch from now())::int - 5, 2, 1)`, false, 0},
		{`fresh agent`, `insert into active_jobs (system_job_id, agent_name, last_heartbeat) values ($1, 'agent', extract(epoch from now())::int - 5)`, false, 0},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id := base - int64(i)
			if tt.row != `` {
				mustExec(t, sess, tt.row, id)
			}

			held, err := claimForCleanup(sess, id, thisJanitor, seconds(staleAfter))
			if err != nil {
				t.Fatal(err)
			}
			if held != tt.wantClaimed {
				t.Fatalf("claimed: %v, want %v", held, tt.wantClaimed)
			}

			row, err := sess.QueryRow(`select coalesce(agent_name, ''), attempt_count from active_jobs where system_job_id = $1`, id)
			if err != nil {
				t.Fatal(err)
			}
			var agent string
			var attempts int
			if err := row.Scan(&agent, &attempts); err != nil {
				t.Fatal(err)
			}
			if got := agent == thisJanitor; got != tt.wantClaimed {
				t.Errorf("held by %q; want this janitor: %v", agent, tt.wantClaimed)
			}
			if tt.wantClaimed && attempts != tt.wantAttempts {
				t.Errorf("attempts %d, want %d", attempts, tt.wantAttempts)
			}
		})
	}

}

func mustExec(t *testing.T, sess *Session, query string, args ...any) {
	t.Helper()
	if _, err := sess.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}
