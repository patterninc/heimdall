package heimdall

import (
	"reflect"
	"testing"

	jobStatus "github.com/patterninc/heimdall/pkg/object/job/status"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// The query string of GET /jobs becomes the store's typed query. Status names match as in the
// catalog: in any case, an unknown one dropped, and a list of only unknown ones matches nothing.
// Paging parameters it doesn't understand fall back to the defaults, as they always have.
func TestJobsFilterQuery(t *testing.T) {

	tests := []struct {
		name   string
		filter jobsFilter
		want   plugin.JobsQuery
		wantOK bool
	}{
		{`empty matches everything`, jobsFilter{}, plugin.JobsQuery{}, true},
		{`patterns`, jobsFilter{ID: `a%`, Name: `b_`, Version: `1`, Username: `bob`, Command: `c%`, Cluster: `k%`},
			plugin.JobsQuery{ID: `a%`, Name: `b_`, Version: `1`, User: `bob`, Command: `c%`, Cluster: `k%`}, true},
		{`statuses in any case, with spaces`, jobsFilter{Status: ` new , RUNNING,Canceled`},
			plugin.JobsQuery{Statuses: []jobStatus.Status{jobStatus.New, jobStatus.Running, jobStatus.Canceled}}, true},
		{`an unknown status is dropped`, jobsFilter{Status: `NEW,DONE`}, plugin.JobsQuery{Statuses: []jobStatus.Status{jobStatus.New}}, true},
		{`only unknown statuses match nothing`, jobsFilter{Status: `DONE`}, plugin.JobsQuery{}, false},
		{`tags`, jobsFilter{Tags: `t1, t2,,`}, plugin.JobsQuery{Tags: []string{`t1`, `t2`}}, true},
		{`order by id, ascending`, jobsFilter{OrderBy: `id`, Direction: `ASC`}, plugin.JobsQuery{OrderBy: plugin.OrderByID, Ascending: true}, true},
		{`order by created_at`, jobsFilter{OrderBy: `created_at`, Direction: `desc`}, plugin.JobsQuery{OrderBy: plugin.OrderByCreated}, true},
		{`order by updated_at`, jobsFilter{OrderBy: `updated_at`}, plugin.JobsQuery{OrderBy: plugin.OrderByUpdated}, true},
		{`unknown order and direction`, jobsFilter{OrderBy: `job_id; drop table jobs`, Direction: `up`}, plugin.JobsQuery{}, true},
		{`cursor and limit`, jobsFilter{Cursor: `abc`, Limit: `20`}, plugin.JobsQuery{Cursor: `abc`, Limit: 20}, true},
		{`limit not a number`, jobsFilter{Limit: `lots`}, plugin.JobsQuery{}, true},
		{`limit not positive`, jobsFilter{Limit: `0`}, plugin.JobsQuery{}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := tt.filter.query()
			if ok != tt.wantOK {
				t.Fatalf("ok %v, want %v", ok, tt.wantOK)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}

}
