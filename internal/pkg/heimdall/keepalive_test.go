package heimdall

import (
	"testing"
	"time"

	"github.com/patterninc/heimdall/test/pkg/testdb"
)

// A worker's keepalive refreshes only its own RUN claim. When a janitor holds the job for cleanup,
// even a janitor in the same agent and so under the same name, the keepalive must leave that claim
// alone: otherwise a failed cleanup never goes stale and is never retried.
func TestKeepaliveRefreshesOnlyRunClaims(t *testing.T) {

	sess, err := testdb.Open(t).NewSession(true) // rolled back on Close
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	const agent = `keepalive-test-agent`
	base := -time.Now().UnixMicro() // ids no real job or other run uses

	tests := []struct {
		name      string
		agent     string
		routine   int // 1 RUN, 2 CLEANUP
		wantFresh bool
	}{
		{`the agent's own RUN claim`, agent, 1, true},
		{`a CLEANUP claim under the agent's name`, agent, 2, false},
		{`another agent's RUN claim`, `keepalive-test-other`, 1, false},
	}
	for i, tt := range tests {
		id := base - int64(i)
		if _, err := sess.Exec(`insert into active_jobs (system_job_id, agent_name, last_heartbeat, routine_type_id) values ($1, $2, extract(epoch from now())::int - 60, $3)`, id, tt.agent, tt.routine); err != nil {
			t.Fatal(err)
		}
		if _, err := sess.Exec(queryActiveJobKeepalive, id, agent); err != nil {
			t.Fatal(err)
		}
	}

	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			row, err := sess.QueryRow(`select last_heartbeat > extract(epoch from now())::int - 30 from active_jobs where system_job_id = $1`, base-int64(i))
			if err != nil {
				t.Fatal(err)
			}
			var fresh bool
			if err := row.Scan(&fresh); err != nil {
				t.Fatal(err)
			}
			if fresh != tt.wantFresh {
				t.Errorf("heartbeat refreshed: %v, want %v", fresh, tt.wantFresh)
			}
		})
	}

}
