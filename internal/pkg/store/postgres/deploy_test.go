package postgres

import (
	"context"
	"fmt"
	"maps"
	"testing"

	"github.com/patterninc/heimdall/test/pkg/testdb"
)

// TestDeployIsRepeatable deploys the schema a second time with the store's Deploy (testdb deployed
// it first, from the same list file) and checks that it doesn't fail and that the reference tables
// still hold exactly their rows.
func TestDeployIsRepeatable(t *testing.T) {

	db := &Database{ConnectionString: testdb.DSN(t)}
	if err := db.Deploy(context.Background(), testdb.ListFile()); err != nil {
		t.Fatalf("deploy again: %v", err)
	}

	lifecycle := map[int]string{1: `ACTIVE`, 2: `INACTIVE`, 3: `DELETED`}
	tests := []struct {
		table  string
		column string // the table's <column>_id and <column>_name columns
		want   map[int]string
	}{
		{`command_statuses`, `command_status`, lifecycle},
		{`cluster_statuses`, `cluster_status`, lifecycle},
		{`job_statuses`, `job_status`, map[int]string{1: `NEW`, 2: `ACCEPTED`, 3: `RUNNING`, 4: `FAILED`, 5: `KILLED`, 6: `SUCCEEDED`, 7: `CANCELING`, 8: `CANCELED`}},
		{`routine_types`, `routine_type`, map[int]string{1: `RUN`, 2: `CLEANUP`}},
	}

	sess, err := db.NewSession(false)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	for _, tt := range tests {
		t.Run(tt.table, func(t *testing.T) {
			// names come from the test table above, never from input
			rows, err := sess.Query(fmt.Sprintf(`select %[1]s_id, %[1]s_name from %[2]s`, tt.column, tt.table))
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()

			got := map[int]string{}
			for rows.Next() {
				var id int
				var name string
				if err := rows.Scan(&id, &name); err != nil {
					t.Fatal(err)
				}
				got[id] = name
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}

			if !maps.Equal(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}

}

// A job's active_jobs row starts as a RUN routine with no attempts: the row an agent claims.
// The janitor marks rows it cleans up as CLEANUP and counts its attempts.
func TestActiveJobsRowStartsAsRun(t *testing.T) {

	sess, err := (&Database{ConnectionString: testdb.DSN(t)}).NewSession(true)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	if _, err := sess.Exec(`insert into active_jobs (system_job_id) values (-1)`); err != nil {
		t.Fatal(err)
	}
	row, err := sess.QueryRow(`select rt.routine_type_name, aj.attempt_count from active_jobs aj join routine_types rt on rt.routine_type_id = aj.routine_type_id where aj.system_job_id = -1`)
	if err != nil {
		t.Fatal(err)
	}
	var routine string
	var attempts int
	if err := row.Scan(&routine, &attempts); err != nil {
		t.Fatal(err)
	}
	if routine != `RUN` || attempts != 0 {
		t.Errorf("new row: routine %s, attempts %d; want RUN, 0", routine, attempts)
	}

}
