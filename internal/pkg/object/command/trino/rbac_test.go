package trino

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	heimdallContext "github.com/patterninc/heimdall/pkg/context"
	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/job"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// fixedVerdict is an rbac that allows every query, or none.
type fixedVerdict bool

func (v fixedVerdict) HasAccess(context.Context, string, string) (bool, error) {
	return bool(v), nil
}

// fakeTrino answers every statement as finished, and counts the statements it was sent.
func fakeTrino(t *testing.T) (endpoint string, statements *atomic.Int32) {
	t.Helper()
	statements = &atomic.Int32{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		statements.Add(1)
		w.Write([]byte(`{"stats":{"state":"FINISHED"}}`))
	}))
	t.Cleanup(srv.Close)
	return srv.URL, statements
}

// Execute runs the job's query past its cluster's rbacs. Under on_deny: block a denial fails the
// job before the query reaches Trino; under warn the query runs and the job's stderr says which
// rbac would have denied it, so its user can see what block would do.
func TestTrinoHonoursOnDeny(t *testing.T) {
	tests := []struct {
		name           string
		verdict        fixedVerdict
		onDeny         cluster.OnDeny
		wantDenied     bool // Execute returns ErrQueryDenied
		wantStatements int32
		wantStderr     string // empty: nothing written
	}{
		{`allowed`, true, cluster.OnDenyBlock, false, 1, ``},
		{`denied, block`, false, cluster.OnDenyBlock, true, 0, ``},
		{`denied, warn`, false, cluster.OnDenyWarn, false, 1, "warning: rbac lake: query denied for user alice\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			endpoint, statements := fakeTrino(t)

			c := &cluster.Cluster{RBACs: []*cluster.RBAC{{Name: `lake`, OnDeny: tt.onDeny, AccessChecker: tt.verdict}}}
			c.Context = heimdallContext.New(map[string]any{`endpoint`: endpoint})

			j := &job.Job{}
			j.ID, j.User = `job-1`, `alice`
			j.Context = heimdallContext.New(map[string]any{`query`: `select 1`})

			dir := t.TempDir()
			r := &plugin.Runtime{WorkingDirectory: dir, ResultDirectory: dir}
			var err error
			if r.Stdout, err = os.Create(filepath.Join(dir, `stdout`)); err != nil {
				t.Fatal(err)
			}
			if r.Stderr, err = os.Create(filepath.Join(dir, `stderr`)); err != nil {
				t.Fatal(err)
			}

			err = newCommandContext().Execute(t.Context(), r, j, c)

			if denied := errors.Is(err, cluster.ErrQueryDenied); denied != tt.wantDenied {
				t.Errorf("Execute: err = %v, want denied = %v", err, tt.wantDenied)
			}
			if !tt.wantDenied && err != nil {
				t.Errorf("Execute: %v", err)
			}
			if got := statements.Load(); got != tt.wantStatements {
				t.Errorf("Trino got %d statements, want %d", got, tt.wantStatements)
			}
			stderr, err := os.ReadFile(filepath.Join(dir, `stderr`))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(stderr), tt.wantStderr) || (tt.wantStderr == `` && len(stderr) > 0) {
				t.Errorf("stderr = %q, want %q", stderr, tt.wantStderr)
			}
		})
	}
}
