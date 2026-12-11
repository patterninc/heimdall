package health

import (
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/patterninc/heimdall/internal/pkg/store/postgres"
	"github.com/patterninc/heimdall/pkg/plugin"
	"github.com/patterninc/heimdall/test/pkg/testdb"
)

// Without settings, the plugin runs the default query and answers the default response; an empty
// query is rejected.
func TestDefaultsAndInit(t *testing.T) {
	h := New()
	if h.Query != `select 1 from cluster_statuses` || h.Response != `{"status":"ok"}` {
		t.Errorf("defaults %q, %q", h.Query, h.Response)
	}
	if err := (&Health{}).Init(); !errors.Is(err, ErrQueryRequired) {
		t.Errorf("Init with no query: %v, want ErrQueryRequired", err)
	}
}

type plainStorer struct{}

func (plainStorer) Commands() plugin.CommandStore { return nil }
func (plainStorer) Clusters() plugin.ClusterStore { return nil }
func (plainStorer) Jobs() plugin.JobStore         { return nil }

// The check needs a SQL store; with any other, startup fails.
func TestHandlerNeedsSQLStore(t *testing.T) {
	if _, err := New().Handler(plugin.Host{Store: plugin.NewStore(plainStorer{})}); !errors.Is(err, plugin.ErrNotSQLStore) {
		t.Errorf("Handler: %v, want ErrNotSQLStore", err)
	}
}

// Only GET and HEAD: a check changes nothing.
func TestOnlyReads(t *testing.T) {
	rec := httptest.NewRecorder()
	(&checkHandler{db: &sql.DB{}}).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, `/health`, nil))
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get(`Allow`) != `GET, HEAD` {
		t.Errorf("POST = %d, Allow %q; want 405, GET, HEAD", rec.Code, rec.Header().Get(`Allow`))
	}
}

// Against a deployed database: 200 with the configured response when the query returns 1, and a
// fixed 503 otherwise, saying nothing about why.
func TestCheck(t *testing.T) {

	store := plugin.NewStore(postgres.New(&postgres.Database{ConnectionString: testdb.DSN(t)}))

	tests := []struct {
		name, query, response string
		wantStatus            int
		wantBody, wantType    string
	}{
		{`default`, defaultQuery, defaultResponse, http.StatusOK, `{"status":"ok"}`, `application/json`},
		{`own response`, defaultQuery, `healthy`, http.StatusOK, `healthy`, `text/plain; charset=utf-8`},
		{`not 1`, `select 2`, defaultResponse, http.StatusServiceUnavailable, `{"status":"error"}`, `application/json`},
		{`no rows`, `select 1 from cluster_statuses where false`, defaultResponse, http.StatusServiceUnavailable, `{"status":"error"}`, `application/json`},
		{`bad query`, `select nope from nowhere`, defaultResponse, http.StatusServiceUnavailable, `{"status":"error"}`, `application/json`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler, err := (&Health{Query: tt.query, Response: tt.response}).Handler(plugin.Host{Store: store})
			if err != nil {
				t.Fatal(err)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, `/health`, nil))
			if rec.Code != tt.wantStatus || rec.Body.String() != tt.wantBody || rec.Header().Get(`Content-Type`) != tt.wantType {
				t.Errorf("= %d %q (%s), want %d %q (%s)", rec.Code, rec.Body.String(), rec.Header().Get(`Content-Type`), tt.wantStatus, tt.wantBody, tt.wantType)
			}
		})
	}

}
