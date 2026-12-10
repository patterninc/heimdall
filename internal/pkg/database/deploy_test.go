package database_test

import (
	"fmt"
	"maps"
	"testing"

	"github.com/patterninc/heimdall/test/pkg/testdb"
)

// TestDeployIsRepeatable deploys the schema a second time (testdb.Open did the first) and checks
// that it doesn't fail and that the status reference tables still hold exactly their rows.
func TestDeployIsRepeatable(t *testing.T) {

	db := testdb.Open(t)
	testdb.DeploySchema(t, db)

	lifecycle := map[int]string{1: `ACTIVE`, 2: `INACTIVE`, 3: `DELETED`}
	tests := []struct {
		kind string // <kind>_statuses table
		want map[int]string
	}{
		{`command`, lifecycle},
		{`cluster`, lifecycle},
		{`job`, map[int]string{1: `NEW`, 2: `ACCEPTED`, 3: `RUNNING`, 4: `FAILED`, 5: `KILLED`, 6: `SUCCEEDED`, 7: `CANCELING`, 8: `CANCELED`}},
	}

	sess, err := db.NewSession(false)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	for _, tt := range tests {
		t.Run(tt.kind, func(t *testing.T) {
			// the kind comes from the test table above, never from input
			rows, err := sess.Query(fmt.Sprintf(`select %[1]s_status_id, %[1]s_status_name from %[1]s_statuses`, tt.kind))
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
