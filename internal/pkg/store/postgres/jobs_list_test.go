package postgres

import (
	"encoding/base64"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/patterninc/heimdall/pkg/plugin"
)

func TestJobsCursorRoundTrip(t *testing.T) {

	tests := []struct {
		name  string
		order plugin.JobsOrder
		value any
		want  any // as the query takes it
	}{
		{`submitted`, plugin.OrderBySubmitted, int64(42), int64(42)},
		{`created at`, plugin.OrderByCreated, 1700000000, int64(1700000000)},
		{`job id`, plugin.OrderByID, `job-42`, `job-42`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := decodeJobsCursor(encodeJobsCursor(tt.value, 42), jobsOrders[tt.order])
			if err != nil {
				t.Fatal(err)
			}
			if got.ID != 42 || !reflect.DeepEqual(got.value, tt.want) {
				t.Errorf("got id %d, value %#v; want 42, %#v", got.ID, got.value, tt.want)
			}
		})
	}

}

// A cursor that isn't ours, or was made for another sort, is the client's mistake.
func TestDecodeJobsCursorRejects(t *testing.T) {

	tests := []struct {
		name   string
		cursor string
		order  plugin.JobsOrder
	}{
		{`not base64`, `not base64!`, plugin.OrderBySubmitted},
		{`not json`, base64.StdEncoding.EncodeToString([]byte(`not json`)), plugin.OrderBySubmitted},
		{`no sort value`, encodeJobsCursor(nil, 7), plugin.OrderBySubmitted},
		{`text value, number sort`, encodeJobsCursor(`yesterday`, 7), plugin.OrderByUpdated},
		{`number value, text sort`, encodeJobsCursor(1700000000, 7), plugin.OrderByID},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := decodeJobsCursor(tt.cursor, jobsOrders[tt.order]); !errors.Is(err, plugin.ErrInvalidCursor) {
				t.Errorf("got error %v, want %v", err, plugin.ErrInvalidCursor)
			}
		})
	}

}

// TestJobsListQueries checks the sort each list query was rendered with: the column and its
// system_job_id tiebreaker in the same direction, and the cursor seek on the same terms.
func TestJobsListQueries(t *testing.T) {

	tests := []struct {
		order     plugin.JobsOrder
		ascending bool
		orderBy   string
		seek      []string
	}{
		{plugin.OrderBySubmitted, false, "j.system_job_id desc,\n    j.system_job_id desc",
			[]string{`j.system_job_id < $10::bigint or`, `(j.system_job_id = $10::bigint and j.system_job_id < $9)`}},
		{plugin.OrderByID, true, "j.job_id asc,\n    j.system_job_id asc",
			[]string{`j.job_id > $10::text or`, `(j.job_id = $10::text and j.system_job_id > $9)`}},
		{plugin.OrderByCreated, false, "j.created_at desc,\n    j.system_job_id desc",
			[]string{`j.created_at < $10::bigint or`, `(j.created_at = $10::bigint and j.system_job_id < $9)`}},
		{plugin.OrderByUpdated, true, "j.updated_at asc,\n    j.system_job_id asc",
			[]string{`j.updated_at > $10::bigint or`, `(j.updated_at = $10::bigint and j.system_job_id > $9)`}},
	}
	for _, tt := range tests {
		t.Run(string(tt.order), func(t *testing.T) {
			q := jobsOrders[tt.order].query(tt.ascending)
			if strings.Contains(q, `{{`) {
				t.Errorf("query still has template actions:\n%s", q)
			}
			if !strings.Contains(q, "order by\n    "+tt.orderBy+"\n") {
				t.Errorf("query doesn't order by %q:\n%s", tt.orderBy, q)
			}
			for _, s := range tt.seek {
				if !strings.Contains(q, s) {
					t.Errorf("query doesn't seek with %q:\n%s", s, q)
				}
			}
		})
	}

}
