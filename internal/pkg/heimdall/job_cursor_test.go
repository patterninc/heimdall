package heimdall

import (
	"encoding/base64"
	"errors"
	"reflect"
	"testing"

	"github.com/patterninc/heimdall/internal/pkg/database"
)

func TestJobsCursorRoundTrip(t *testing.T) {
	tests := []struct {
		name  string
		value any
		want  any // JSON numbers decode as float64
	}{
		{`int sort value`, 1700000000, float64(1700000000)},
		{`string sort value`, `job-42`, `job-42`},
		{`no sort value`, nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := decodeJobsCursor(encodeJobsCursor(tt.value, 42))
			if err != nil {
				t.Fatal(err)
			}
			if want := (&jobsCursor{Value: tt.want, ID: 42}); !reflect.DeepEqual(got, want) {
				t.Errorf("got %+v, want %+v", got, want)
			}
		})
	}
}

func TestDecodeJobsCursorRejectsGarbage(t *testing.T) {
	for _, s := range []string{`not base64!`, base64.StdEncoding.EncodeToString([]byte(`not json`))} {
		if _, err := decodeJobsCursor(s); !errors.Is(err, ErrInvalidCursor) {
			t.Errorf("decode %q: got error %v, want %v", s, err, ErrInvalidCursor)
		}
	}
}

func TestApplyKeysetSeek(t *testing.T) {
	const query = "select 1 from jobs j\nwhere\n    j.job_name like $1\norder by\n    j.system_job_id desc"

	tests := []struct {
		name     string
		filter   database.Filter // order_by and direction, as getJobs receives them
		cursor   *jobsCursor
		want     string // the condition added after `j.job_name like $1 and`, empty for none
		wantArgs []any  // args after the name filter's
		wantErr  error
	}{
		{
			name:   `first page`,
			filter: database.Filter{},
		},
		{
			name:     `default sort seeks on system_job_id`,
			filter:   database.Filter{},
			cursor:   &jobsCursor{Value: float64(7), ID: 7},
			want:     `j.system_job_id < $2`,
			wantArgs: []any{int64(7)},
		},
		{
			name:     `ascending flips the comparison`,
			filter:   database.Filter{`direction`: `ASC`},
			cursor:   &jobsCursor{ID: 7},
			want:     `j.system_job_id > $2`,
			wantArgs: []any{int64(7)},
		},
		{
			name:     `unknown order_by falls back to system_job_id`,
			filter:   database.Filter{`order_by`: `job_id; drop table jobs`},
			cursor:   &jobsCursor{ID: 7},
			want:     `j.system_job_id < $2`,
			wantArgs: []any{int64(7)},
		},
		{
			name:     `int column breaks ties on system_job_id`,
			filter:   database.Filter{`order_by`: `created_at`},
			cursor:   &jobsCursor{Value: float64(1700000000), ID: 7},
			want:     `(j.created_at < $2 or (j.created_at = $2 and j.system_job_id < $3))`,
			wantArgs: []any{int64(1700000000), int64(7)},
		},
		{
			name:     `string column`,
			filter:   database.Filter{`order_by`: `id`, `direction`: `asc`},
			cursor:   &jobsCursor{Value: `job-42`, ID: 7},
			want:     `(j.job_id > $2 or (j.job_id = $2 and j.system_job_id > $3))`,
			wantArgs: []any{`job-42`, int64(7)},
		},
		{
			name:    `int column with a non-number cursor value`,
			filter:  database.Filter{`order_by`: `updated_at`},
			cursor:  &jobsCursor{Value: `yesterday`, ID: 7},
			wantErr: ErrInvalidCursor,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sort := resolveSortColumns(&tt.filter)
			if len(tt.filter) != 0 {
				t.Errorf("resolveSortColumns left %v in the filter", tt.filter)
			}

			got, args, err := applyKeysetSeek(query, []any{`name`}, sort, tt.cursor)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("got error %v, want %v", err, tt.wantErr)
			}
			if err != nil {
				return
			}

			want, wantArgs := query, append([]any{`name`}, tt.wantArgs...)
			if tt.want != `` {
				want = "select 1 from jobs j\nwhere\n    j.job_name like $1 and\n    " + tt.want + "\norder by\n    j.system_job_id desc"
			}
			if got != want {
				t.Errorf("query:\n%s\nwant:\n%s", got, want)
			}
			if !reflect.DeepEqual(args, wantArgs) {
				t.Errorf("args %v, want %v", args, wantArgs)
			}
		})
	}
}
