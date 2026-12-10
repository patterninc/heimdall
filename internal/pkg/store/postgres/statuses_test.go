package postgres

import (
	"reflect"
	"testing"

	jobStatus "github.com/patterninc/heimdall/pkg/object/job/status"
	"github.com/patterninc/heimdall/pkg/object/status"
	"github.com/patterninc/heimdall/test/pkg/testdb"
)

// The status tables are lookup tables for the Go enums: the store writes enum values as ids, and
// the API lists the enums' names. A status added to one side only would break one or the other.
func TestStatusTablesMatchEnums(t *testing.T) {

	sess, err := (&Database{ConnectionString: testdb.DSN(t)}).NewSession(false)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	tests := []struct {
		table, column string
		ids           map[int]string
	}{
		{`command_statuses`, `command_status`, catalogStatusIDs()},
		{`cluster_statuses`, `cluster_status`, catalogStatusIDs()},
		{`job_statuses`, `job_status`, jobStatusIDs()},
	}
	for _, tt := range tests {
		t.Run(tt.table, func(t *testing.T) {
			rows, err := sess.Query(`select ` + tt.column + `_id, ` + tt.column + `_name from ` + tt.table)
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
			if !reflect.DeepEqual(got, tt.ids) {
				t.Errorf("table has %v, enum has %v", got, tt.ids)
			}
		})
	}

}

// catalogStatusIDs maps each command and cluster status to its name, from the enum.
func catalogStatusIDs() map[int]string {
	ids := map[int]string{}
	for _, name := range status.Names() {
		var s status.Status
		if err := s.UnmarshalYAML(func(v any) error { *v.(*string) = name; return nil }); err != nil {
			panic(err)
		}
		ids[int(s)] = name
	}
	return ids
}

// jobStatusIDs maps each job status to its name, from the enum.
func jobStatusIDs() map[int]string {
	ids := map[int]string{}
	for _, name := range jobStatus.Names() {
		var s jobStatus.Status
		if err := s.UnmarshalYAML(func(v any) error { *v.(*string) = name; return nil }); err != nil {
			panic(err)
		}
		ids[int(s)] = name
	}
	return ids
}
