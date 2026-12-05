package heimdall

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gorilla/mux"

	"github.com/patterninc/heimdall/pkg/object/job"
)

// queryPayload stands in for the request types payloadHandler decodes into.
type queryPayload struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	User string `json:"user"`
	Keep string `json:"keep"`
}

// newQueryRequest builds a request as the router hands it to applyQuery: path vars set by mux,
// and the caller (if any) put on the context by the auth middleware.
func newQueryRequest(method, target string, vars map[string]string, user string) *http.Request {
	r := httptest.NewRequest(method, target, nil)
	if vars == nil {
		vars = map[string]string{}
	}
	r = mux.SetURLVars(r, vars)
	if user != `` {
		r = r.WithContext(context.WithValue(r.Context(), userNameKey, user))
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

// WHAT: path variables win over query parameters. In handler.go applyQuery, merge the URL query
// into a fresh map first, then the path vars, then the caller:
//
//	values := map[string]string{}
//	for k, vs := range r.URL.Query() { for _, v := range vs { values[k] = v } }
//	for k, v := range mux.Vars(r) { values[k] = v }
//	values[jsonUserKey] = username
//
// WHY: today the query is applied on top of the path vars, so PUT /api/v1/command/a?id=b upserts
// command b, and GET /api/v1/job/a?id=b reads job b. Anything that trusts the path (access logs,
// a proxy rule, Phase 3 per-object authorization) sees one object while another is changed.
func TestWantPathVariablesWinOverQuery(t *testing.T) {
	t.Skip("want: path variables win over query parameters")

	var got queryPayload
	r := newQueryRequest(http.MethodPut, `/api/v1/command/a?id=b`, map[string]string{`id`: `a`}, testUser)
	if err := applyQuery(&got, r); err != nil {
		t.Fatalf("applyQuery: %v", err)
	}
	if got.ID != `a` {
		t.Errorf("PUT /command/a?id=b targets %q, want a", got.ID)
	}
}

// WHAT: writes take their fields from the JSON body and the path only. In handler.go applyQuery,
// merge r.URL.Query() only for GET (filters and paging live there); no write endpoint reads one:
//
//	if r.Method == http.MethodGet {
//		for k, vs := range r.URL.Query() { ... }
//	}
//
// WHY: any field can be mass-assigned through the URL on a write. POST /api/v1/job?canceled_by=x&error=y
// stores both, because insertJob writes j.CanceledBy and j.Error as given (job_dal.go). The
// planned fix for body mass assignment (explicit request types) doesn't cover this path unless
// the query merge goes too.
func TestWantWritesIgnoreQueryParameters(t *testing.T) {
	t.Skip("want: writes ignore query parameters")

	var got job.Job
	r := newQueryRequest(http.MethodPost, `/api/v1/job?canceled_by=mallory&error=fake`, nil, testUser)
	if err := applyQuery(&got, r); err != nil {
		t.Fatalf("applyQuery: %v", err)
	}
	if got.CanceledBy != `` || got.Error != `` {
		t.Errorf("POST /job?canceled_by=mallory&error=fake set canceled_by=%q error=%q, want both empty", got.CanceledBy, got.Error)
	}
}
