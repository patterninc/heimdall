package heimdall

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/babourine/x/pkg/set"

	"github.com/patterninc/heimdall/pkg/object/job"
	jobStatus "github.com/patterninc/heimdall/pkg/object/job/status"
	"github.com/patterninc/heimdall/pkg/plugin"
	"github.com/patterninc/heimdall/pkg/result"
)

// numberedRows is a result with n rows: [[0],[1],...].
func numberedRows(n int) string {
	rows := make([]string, n)
	for i := range rows {
		rows[i] = `[` + strconv.Itoa(i) + `]`
	}
	return `{"columns":[{"name":"n","type":"int"}],"data":[` + strings.Join(rows, `,`) + `]}`
}

// encodePreview is the body the handler sends for p.
func encodePreview(t *testing.T, p *resultPreview) string {
	t.Helper()
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(p); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// TestReadResultPreview: the first limit rows, columns and rows passed through as raw JSON, and
// truncated when at least one more row exists. Keys may come in any order; a file that isn't
// {"columns": [...], "data": [[...], ...]} is an error.
func TestReadResultPreview(t *testing.T) {

	const cols = `[{"name":"n","type":"int"}]`

	tests := []struct {
		name    string
		file    string
		limit   int
		want    string // the encoded preview
		wantErr bool
	}{
		{name: `fewer rows than limit`, file: numberedRows(2), limit: 3,
			want: `{"columns":` + cols + `,"data":[[0],[1]],"truncated":false}`},
		{name: `exactly limit rows`, file: numberedRows(3), limit: 3,
			want: `{"columns":` + cols + `,"data":[[0],[1],[2]],"truncated":false}`},
		{name: `more rows than limit`, file: numberedRows(4), limit: 3,
			want: `{"columns":` + cols + `,"data":[[0],[1],[2]],"truncated":true}`},
		{name: `limit 1`, file: numberedRows(2), limit: 1,
			want: `{"columns":` + cols + `,"data":[[0]],"truncated":true}`},
		{name: `values kept exactly`, file: `{"columns":[],"data":[[9007199254740993, 0.10000000000000000001, 1e400, "<a&b>"]]}`, limit: 5,
			want: `{"columns":[],"data":[[9007199254740993,0.10000000000000000001,1e400,"<a&b>"]],"truncated":false}`},
		{name: `data before columns, truncated`, file: `{"data":[[1],[2],[{"x":[3]}]],"columns":` + cols + `}`, limit: 1,
			want: `{"columns":` + cols + `,"data":[[1]],"truncated":true}`},
		{name: `data before columns, all rows`, file: `{"data":[[1]],"columns":` + cols + `}`, limit: 1,
			want: `{"columns":` + cols + `,"data":[[1]],"truncated":false}`},
		{name: `unknown keys skipped`, file: `{"meta":{"a":[1,{"b":2}]},"columns":` + cols + `,"x":1,"data":[[1]]}`, limit: 1,
			want: `{"columns":` + cols + `,"data":[[1]],"truncated":false}`},
		{name: `whitespace`, file: "{ \"columns\" : [ ] ,\n \"data\" : [ [ 1 , 2 ] ] }\n", limit: 1,
			want: `{"columns":[],"data":[[1,2]],"truncated":false}`},
		{name: `no rows`, file: `{"columns":` + cols + `}`, limit: 1,
			want: `{"columns":` + cols + `,"data":[],"truncated":false}`},
		{name: `empty data`, file: `{"columns":` + cols + `,"data":[]}`, limit: 1,
			want: `{"columns":` + cols + `,"data":[],"truncated":false}`},
		{name: `empty object`, file: `{}`, limit: 1,
			want: `{"columns":[],"data":[],"truncated":false}`},
		{name: `not an object`, file: `[[1]]`, limit: 1, wantErr: true},
		{name: `null`, file: `null`, limit: 1, wantErr: true},
		{name: `empty file`, file: ``, limit: 1, wantErr: true},
		{name: `columns not an array`, file: `{"columns":1,"data":[]}`, limit: 1, wantErr: true},
		{name: `data not an array`, file: `{"data":{"a":1}}`, limit: 1, wantErr: true},
		{name: `row not an array`, file: `{"data":[1]}`, limit: 1, wantErr: true},
		{name: `truncated json`, file: `{"columns":[],"data":[[1],`, limit: 5, wantErr: true},
		{name: `broken row after the limit, data first`, file: `{"data":[[1],[2,}]],"columns":[]}`, limit: 1, wantErr: true},
		{name: `no closing brace`, file: `{"columns":[],"data":[[1]]`, limit: 1, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := readResultPreview(strings.NewReader(tt.file), tt.limit)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("got %s, want an error", encodePreview(t, p))
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := encodePreview(t, p); got != tt.want+"\n" {
				t.Errorf("got  %s\nwant %s", got, tt.want)
			}
		})
	}

}

// TestReadResultPreviewLimitMax: limit 1000 of 1001 rows sends rows 0..999, truncated.
func TestReadResultPreviewLimitMax(t *testing.T) {

	p, err := readResultPreview(strings.NewReader(numberedRows(maxResultLimit+1)), maxResultLimit)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Data) != maxResultLimit || string(p.Data[maxResultLimit-1]) != `[999]` || !p.Truncated {
		t.Errorf("got %d rows, last %s, truncated %v; want 1000 rows, last [999], truncated", len(p.Data), p.Data[len(p.Data)-1], p.Truncated)
	}

}

// errAfter is a reader that serves its prefix, then fails: reading past the prefix fails the test.
type errAfter struct{ r io.Reader }

func (e errAfter) Read(b []byte) (int, error) {
	n, err := e.r.Read(b)
	if err == io.EOF {
		return n, errors.New(`read past the first rows`)
	}
	return n, err
}

// TestReadResultPreviewStopsReading: with columns first, nothing after the row that proves the
// result is truncated is read.
func TestReadResultPreviewStopsReading(t *testing.T) {

	r := errAfter{strings.NewReader(`{"columns":[],"data":[[1],[2]`)}
	p, err := readResultPreview(r, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Data) != 1 || !p.Truncated {
		t.Errorf("got %d rows, truncated %v; want 1 row, truncated", len(p.Data), p.Truncated)
	}

}

// getResult calls getJobFile for job j1's file with the query, as caller; the job is owned by
// carol, root is the only admin, and the job's result file holds file (none if empty).
func getResult(t *testing.T, status jobStatus.Status, caller, filename, query, file string) *httptest.ResponseRecorder {
	t.Helper()

	h, jobs := newFakeJobs()
	h.Admins = &Admins{Users: *set.New([]string{`root`})}
	jobs.item = &job.Job{User: `carol`, Status: status}
	h.ResultDirectory = t.TempDir()
	if err := os.MkdirAll(filepath.Join(h.ResultDirectory, `j1`), 0o700); err != nil {
		t.Fatal(err)
	}
	if file != `` {
		if err := os.WriteFile(filepath.Join(h.ResultDirectory, `j1`, resultFilename), []byte(file), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	r := httptest.NewRequest(http.MethodGet, `/api/v1/job/j1/`+filename+query, nil)
	r.SetPathValue(`id`, `j1`)
	r.SetPathValue(`file`, filename)
	r = r.WithContext(context.WithValue(r.Context(), callerKey, plugin.Caller{User: caller}))
	w := httptest.NewRecorder()
	h.getJobFile(w, r)
	return w
}

// TestGetJobResultLimit: ?limit=N answers the first N rows and truncated; without it the file
// goes out unchanged. A bad limit, or a limit on stdout/stderr, is a 400; the owner check and
// the succeeded-only rule still apply; a result file of another shape is a 500.
func TestGetJobResultLimit(t *testing.T) {

	file := numberedRows(3) + "\n"

	tests := []struct {
		name       string
		caller     string
		status     jobStatus.Status
		filename   string
		query      string
		file       string
		wantStatus int
		wantBody   string
	}{
		{name: `no limit: the file unchanged`, query: ``, file: file, wantStatus: http.StatusOK, wantBody: file},
		{name: `limit 2`, query: `?limit=2`, file: file, wantStatus: http.StatusOK,
			wantBody: `{"columns":[{"name":"n","type":"int"}],"data":[[0],[1]],"truncated":true}` + "\n"},
		{name: `limit 1000`, query: `?limit=1000`, file: file, wantStatus: http.StatusOK,
			wantBody: `{"columns":[{"name":"n","type":"int"}],"data":[[0],[1],[2]],"truncated":false}` + "\n"},
		{name: `limit 0`, query: `?limit=0`, file: file, wantStatus: http.StatusBadRequest},
		{name: `limit 1001`, query: `?limit=1001`, file: file, wantStatus: http.StatusBadRequest},
		{name: `limit -1`, query: `?limit=-1`, file: file, wantStatus: http.StatusBadRequest},
		{name: `limit x`, query: `?limit=x`, file: file, wantStatus: http.StatusBadRequest},
		{name: `limit empty`, query: `?limit=`, file: file, wantStatus: http.StatusBadRequest},
		{name: `limit 1.5`, query: `?limit=1.5`, file: file, wantStatus: http.StatusBadRequest},
		{name: `limit on stdout`, filename: `stdout`, query: `?limit=2`, file: file, wantStatus: http.StatusBadRequest},
		{name: `another user`, caller: `mallory`, query: `?limit=2`, file: file, wantStatus: http.StatusForbidden},
		{name: `job failed`, status: jobStatus.Failed, query: `?limit=2`, file: file, wantStatus: http.StatusNotFound},
		{name: `no result file`, query: `?limit=2`, wantStatus: http.StatusNotFound},
		{name: `result file of another shape`, query: `?limit=2`, file: `[1,2]`, wantStatus: http.StatusInternalServerError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			caller, status, filename := tt.caller, tt.status, tt.filename
			if caller == `` {
				caller = `carol`
			}
			if status == 0 {
				status = jobStatus.Succeeded
			}
			if filename == `` {
				filename = resultFile
			}

			w := getResult(t, status, caller, filename, tt.query, tt.file)

			if w.Code != tt.wantStatus {
				t.Fatalf("got status %d (%s), want %d", w.Code, w.Body, tt.wantStatus)
			}
			if tt.wantBody != `` && w.Body.String() != tt.wantBody {
				t.Errorf("got body %q, want %q", w.Body, tt.wantBody)
			}
		})
	}

}

// TestGetJobResultLimitStreamRows: a result file written by result.StreamRows, with and without
// rows, reads back with ?limit, large integers exact.
func TestGetJobResultLimitStreamRows(t *testing.T) {

	tests := []struct {
		name string
		rows [][]driver.Value
		want string
	}{
		{name: `rows`, rows: [][]driver.Value{{int64(9007199254740993), `a`}, {int64(2), `b`}},
			want: `{"columns":[{"name":"id","type":"BIGINT"},{"name":"name","type":"VARCHAR"}],"data":[[9007199254740993,"a"]],"truncated":true}` + "\n"},
		{name: `no rows`,
			want: `{"columns":[{"name":"id","type":"BIGINT"},{"name":"name","type":"VARCHAR"}],"data":[],"truncated":false}` + "\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := sql.OpenDB(fakeConnector{rows: tt.rows})
			defer db.Close()
			rows, err := db.Query(`select`)
			if err != nil {
				t.Fatal(err)
			}
			var file bytes.Buffer
			if err := result.StreamRows(&file, rows); err != nil {
				t.Fatal(err)
			}

			w := getResult(t, jobStatus.Succeeded, `carol`, resultFile, `?limit=1`, file.String())

			if w.Code != http.StatusOK || w.Body.String() != tt.want {
				t.Errorf("got %d %s\nwant 200 %s", w.Code, w.Body, tt.want)
			}
		})
	}

}

// fakeConnector is a database/sql driver whose every query returns its rows, with columns
// id BIGINT and name VARCHAR: enough to get a real *sql.Rows for result.StreamRows.
type fakeConnector struct{ rows [][]driver.Value }

func (c fakeConnector) Connect(context.Context) (driver.Conn, error) { return fakeConn(c), nil }
func (c fakeConnector) Driver() driver.Driver                        { return nil }

type fakeConn fakeConnector

func (c fakeConn) Prepare(string) (driver.Stmt, error) { return fakeStmt(c), nil }
func (fakeConn) Close() error                          { return nil }
func (fakeConn) Begin() (driver.Tx, error)             { return nil, errors.New(`not supported`) }

type fakeStmt fakeConn

func (fakeStmt) Close() error                               { return nil }
func (fakeStmt) NumInput() int                              { return -1 }
func (fakeStmt) Exec([]driver.Value) (driver.Result, error) { return nil, errors.New(`not supported`) }
func (s fakeStmt) Query([]driver.Value) (driver.Rows, error) {
	return &fakeRows{rows: s.rows}, nil
}

type fakeRows struct{ rows [][]driver.Value }

func (*fakeRows) Columns() []string { return []string{`id`, `name`} }
func (*fakeRows) Close() error      { return nil }
func (r *fakeRows) Next(dest []driver.Value) error {
	if len(r.rows) == 0 {
		return io.EOF
	}
	copy(dest, r.rows[0])
	r.rows = r.rows[1:]
	return nil
}
func (*fakeRows) ColumnTypeDatabaseTypeName(i int) string { return []string{`BIGINT`, `VARCHAR`}[i] }
