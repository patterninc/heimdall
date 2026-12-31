package trino

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	heimdallContext "github.com/patterninc/heimdall/pkg/context"
	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/job"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// A query nobody will read anymore is canceled in Trino, at the last nextUri it gave us.
func TestExecuteCancelsAbandonedQuery(t *testing.T) {
	const running = `{"nextUri":"http://%s/running","stats":{"state":"RUNNING"}}`

	tests := []struct {
		name string
		// poll answers the nth poll; cancel cancels the job
		poll        func(w http.ResponseWriter, r *http.Request, n int, cancel func())
		wantErr     bool
		wantDeletes []string
		wantStderr  string
	}{
		{`canceled between polls`, func(w http.ResponseWriter, r *http.Request, n int, cancel func()) {
			fmt.Fprintf(w, running, r.Host)
			if n == 2 {
				w.(http.Flusher).Flush()
				cancel()
			}
		}, true, []string{`/running`}, `context canceled (last status: RUNNING)`},
		{`canceled during a poll, still queued`, func(_ http.ResponseWriter, r *http.Request, _ int, cancel func()) {
			cancel()
			<-r.Context().Done()
		}, true, []string{`/queued`}, `context canceled (last status: QUEUED)`},
		{`poll fails`, func(w http.ResponseWriter, _ *http.Request, _ int, _ func()) {
			w.WriteHeader(http.StatusBadGateway)
		}, true, []string{`/queued`}, `unexpected status code [502]`},
		{`query fails`, func(w http.ResponseWriter, _ *http.Request, _ int, _ func()) {
			fmt.Fprint(w, `{"stats":{"state":"FAILED"},"error":{"message":"line 1:8: mismatched input"}}`)
		}, true, []string{`/queued`}, `query failed [FAILED]: line 1:8: mismatched input`},
		{`finished with a failed state and no error object`, func(w http.ResponseWriter, _ *http.Request, _ int, _ func()) {
			fmt.Fprint(w, `{"stats":{"state":"FAILED"}}`)
		}, true, nil, `query finished with unexpected status: FAILED`},
		{`finished`, func(w http.ResponseWriter, _ *http.Request, _ int, _ func()) {
			fmt.Fprint(w, `{"stats":{"state":"FINISHED"}}`)
		}, false, nil, ``},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			polls := 0
			var deletes []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method {
				case http.MethodPost:
					fmt.Fprintf(w, `{"nextUri":"http://%s/queued","stats":{"state":"QUEUED"}}`, r.Host)
				case http.MethodGet:
					polls++
					tt.poll(w, r, polls, cancel)
				case http.MethodDelete:
					deletes = append(deletes, r.URL.Path)
					w.WriteHeader(http.StatusNoContent)
				}
			}))

			stderr, err := os.CreateTemp(t.TempDir(), `stderr`)
			if err != nil {
				t.Fatalf("stderr: %v", err)
			}

			j := &job.Job{}
			j.Context = &heimdallContext.Context{`query`: `select 1`}
			c := &cluster.Cluster{}
			c.Context = &heimdallContext.Context{`endpoint`: srv.URL}

			err = (&commandContext{PollInterval: 1}).Execute(ctx, &plugin.Runtime{Stderr: stderr}, j, c)
			srv.Close() // waits for the handlers, so polls and deletes are safe to read

			if (err != nil) != tt.wantErr {
				t.Errorf("Execute: err = %v, want error = %v", err, tt.wantErr)
			}
			if err != nil && tt.wantStderr != `` && !strings.Contains(err.Error(), tt.wantStderr) {
				t.Errorf("Execute error = %q, want it to contain %q", err.Error(), tt.wantStderr)
			}
			if !slices.Equal(deletes, tt.wantDeletes) {
				t.Errorf("DELETE calls = %v, want %v", deletes, tt.wantDeletes)
			}

			body, err := os.ReadFile(stderr.Name())
			if err != nil {
				t.Fatalf("read stderr: %v", err)
			}
			if tt.wantStderr == `` && len(body) != 0 {
				t.Errorf("stderr = %q, want empty", body)
			}
			if tt.wantStderr != `` && !strings.Contains(string(body), tt.wantStderr) {
				t.Errorf("stderr = %q, want it to contain %q", body, tt.wantStderr)
			}
		})
	}
}
