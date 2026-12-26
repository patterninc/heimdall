package heimdall

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/patterninc/heimdall/pkg/object/job"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// queryPayload stands in for the request types payloadHandler decodes into.
type queryPayload struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	User string `json:"user"`
	Keep string `json:"keep"`
}

// newQueryRequest builds a request as the router hands it to applyQuery: path values and the
// pattern that names them set by ServeMux, and the caller (if any) put on the context by the auth
// middleware.
func newQueryRequest(method, target string, vars map[string]string, user string) *http.Request {
	r := httptest.NewRequest(method, target, nil)
	r.Pattern = method + ` /`
	for name, value := range vars {
		r.Pattern += `/{` + name + `}`
		r.SetPathValue(name, value)
	}
	if user != `` {
		r = r.WithContext(context.WithValue(r.Context(), callerKey, plugin.Caller{User: user}))
	}
	return r
}

func TestApplyQuery(t *testing.T) {
	tests := []struct {
		name    string
		method  string
		target  string
		vars    map[string]string
		user    string
		body    queryPayload // what the JSON body already decoded to
		want    queryPayload
		wantErr error
	}{
		{
			name:   `path vars land in the payload`,
			method: http.MethodGet, target: `/api/v1/command/a`,
			vars: map[string]string{`id`: `a`},
			want: queryPayload{ID: `a`},
		},
		{
			name:   `query lands in the payload`,
			method: http.MethodGet, target: `/api/v1/jobs?name=j1`,
			want: queryPayload{Name: `j1`},
		},
		{
			name:   `fields not in vars or query survive`,
			method: http.MethodPut, target: `/api/v1/command/a`,
			vars: map[string]string{`id`: `a`}, user: testUser,
			body: queryPayload{Keep: `from body`},
			want: queryPayload{ID: `a`, User: testUser, Keep: `from body`},
		},
		{
			name:   `user comes from auth, not the body`,
			method: http.MethodPost, target: `/api/v1/job`,
			user: testUser,
			body: queryPayload{User: `mallory@heimdall`},
			want: queryPayload{User: testUser},
		},
		{
			name:   `user comes from auth, not the query`,
			method: http.MethodPost, target: `/api/v1/job?user=mallory@heimdall`,
			user: testUser,
			want: queryPayload{User: testUser},
		},
		{
			name:   `writes ignore the query, keep the body`,
			method: http.MethodPut, target: `/api/v1/command/a?id=b&name=from-query`,
			vars: map[string]string{`id`: `a`}, user: testUser,
			body: queryPayload{Name: `from body`},
			want: queryPayload{ID: `a`, Name: `from body`, User: testUser},
		},
		{
			name:   `path wins over the query on reads`,
			method: http.MethodGet, target: `/api/v1/command/a?id=b&name=n1`,
			vars: map[string]string{`id`: `a`},
			want: queryPayload{ID: `a`, Name: `n1`},
		},
		{
			name:   `read without a caller`,
			method: http.MethodGet, target: `/api/v1/jobs`,
			body: queryPayload{User: `mallory@heimdall`},
			want: queryPayload{User: ``},
		},
		{
			name:   `write without a caller`,
			method: http.MethodPost, target: `/api/v1/job`,
			wantErr: ErrNoCaller,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.body
			err := applyQuery(&got, newQueryRequest(tt.method, tt.target, tt.vars, tt.user))
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr == nil && got != tt.want {
				t.Errorf("payload = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// The path always names the object. The query used to be applied on top of the path vars, so
// GET /api/v1/job/a?id=b read job b, and anything trusting the path (access logs, a proxy rule,
// per-object authorization) saw one object while another was used.
func TestPathVariablesWinOverQuery(t *testing.T) {
	var got queryPayload
	r := newQueryRequest(http.MethodGet, `/api/v1/job/a?id=b`, map[string]string{`id`: `a`}, testUser)
	if err := applyQuery(&got, r); err != nil {
		t.Fatalf("applyQuery: %v", err)
	}
	if got.ID != `a` {
		t.Errorf("GET /job/a?id=b targets %q, want a", got.ID)
	}
}

// Writes take their fields from the JSON body, the path and the caller, never the query: any field
// used to be settable through the URL (POST /api/v1/job?canceled_by=x&error=y stored both, and
// PUT /api/v1/command/a?id=b wrote command b).
func TestWritesIgnoreQueryParameters(t *testing.T) {
	var got job.Job
	r := newQueryRequest(http.MethodPost, `/api/v1/job?canceled_by=mallory&error=fake`, nil, testUser)
	if err := applyQuery(&got, r); err != nil {
		t.Fatalf("applyQuery: %v", err)
	}
	if got.CanceledBy != `` || got.Error != `` {
		t.Errorf("POST /job?canceled_by=mallory&error=fake set canceled_by=%q error=%q, want both empty", got.CanceledBy, got.Error)
	}
}

// statusForError maps each error to the status a client should act on; only errors the client
// can't fix are 500s. Errors keep their status when wrapped with context.
func TestStatusForError(t *testing.T) {
	tests := []struct {
		err  error
		want int
	}{
		{ErrBadRequest, http.StatusBadRequest},
		{ErrInvalidCursor, http.StatusBadRequest},
		{ErrCommandClusterPairNotFound, http.StatusBadRequest},
		{ErrHealthCheckDisabled, http.StatusBadRequest},
		{ErrNoCaller, http.StatusUnauthorized},
		{ErrCallerNotAllowed, http.StatusForbidden},
		{ErrNotJobOwner, http.StatusForbidden},
		{ErrAdminOnly, http.StatusForbidden},
		{ErrUnknownEndpoint, http.StatusNotFound},
		{ErrUnknownJobID, http.StatusNotFound},
		{ErrUnknownCommandID, http.StatusNotFound},
		{ErrUnknownClusterID, http.StatusNotFound},
		{ErrFileNotFound, http.StatusNotFound},
		{ErrResultNotReady, http.StatusNotFound},
		{ErrJobCancelFailed, http.StatusConflict},
		{ErrCatalogEntryDeleted, http.StatusConflict},
		{&http.MaxBytesError{Limit: 1}, http.StatusRequestEntityTooLarge},
		{errors.New(`database is down`), http.StatusInternalServerError},
	}
	for _, tt := range tests {
		t.Run(tt.err.Error(), func(t *testing.T) {
			if got := statusForError(tt.err); got != tt.want {
				t.Errorf("statusForError(%v) = %d, want %d", tt.err, got, tt.want)
			}
			if got := statusForError(fmt.Errorf("context: %w", tt.err)); got != tt.want {
				t.Errorf("wrapped: statusForError = %d, want %d", got, tt.want)
			}
		})
	}
}

// pathValues reads every wildcard the matched pattern names, so applyQuery needs no list of names.
func TestPathValues(t *testing.T) {
	api := http.NewServeMux()
	var got map[string]string
	record := func(w http.ResponseWriter, r *http.Request) { got = pathValues(r) }
	api.HandleFunc(`GET /job/{id}/{file}`, record)
	api.HandleFunc(`GET /jobs`, record)
	api.HandleFunc(`GET /files/{path...}`, record)
	api.HandleFunc(`GET /exact/{$}`, record)

	for _, tt := range []struct {
		path string
		want map[string]string
	}{
		{`/job/j1/stdout`, map[string]string{`id`: `j1`, `file`: `stdout`}},
		{`/job/a%2Fb/stdout`, map[string]string{`id`: `a/b`, `file`: `stdout`}},
		{`/jobs`, map[string]string{}},
		{`/files/a/b`, map[string]string{`path`: `a/b`}},
		{`/exact/`, map[string]string{}},
	} {
		t.Run(tt.path, func(t *testing.T) {
			got = nil
			api.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, tt.path, nil))
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("pathValues = %v, want %v", got, tt.want)
			}
		})
	}
}
