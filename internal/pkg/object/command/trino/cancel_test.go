package trino

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	heimdallContext "github.com/patterninc/heimdall/pkg/context"
	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/job"
	"github.com/patterninc/heimdall/pkg/plugin"
)

const testUser = `service:test`

// cancelableTrino answers the statement API and records the DELETE calls it gets.
type cancelableTrino struct {
	*httptest.Server
	onPoll func(w http.ResponseWriter, r *http.Request, nextUri string)

	mu      sync.Mutex
	deletes []string
	users   []string
}

func newCancelableTrino(t *testing.T, onPoll func(w http.ResponseWriter, r *http.Request, nextUri string)) *cancelableTrino {
	t.Helper()

	f := &cancelableTrino{onPoll: onPoll}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			fmt.Fprintf(w, `{"nextUri":"%s/v1/statement/queued/q1/slug/1","stats":{"state":"QUEUED"}}`, f.URL)
		case http.MethodGet:
			f.onPoll(w, r, f.URL+`/v1/statement/executing/q1/slug/2`)
		case http.MethodDelete:
			f.mu.Lock()
			f.deletes = append(f.deletes, r.URL.Path)
			f.users = append(f.users, r.Header.Get(`X-Trino-User`))
			f.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	t.Cleanup(f.Close)

	return f
}

func (f *cancelableTrino) canceled() ([]string, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.deletes, f.users
}

func execute(ctx context.Context, f *cancelableTrino) (*job.Job, error) {
	j := &job.Job{}
	j.ID = `job-1`
	j.User = testUser
	j.Context = heimdallContext.New(map[string]any{`query`: `select 1`})

	c := &cluster.Cluster{}
	c.Context = heimdallContext.New(map[string]any{`endpoint`: f.URL, `catalog`: `glue`})

	t := &commandContext{PollInterval: 1}
	return j, t.Execute(ctx, &plugin.Runtime{UserAgent: `heimdall/test`}, j, c)
}

func assertCanceledOnce(t *testing.T, f *cancelableTrino, path string) {
	t.Helper()

	deletes, users := f.canceled()
	if len(deletes) != 1 || deletes[0] != path {
		t.Fatalf("DELETE calls = %v, want exactly [%s]", deletes, path)
	}
	if users[0] != testUser {
		t.Errorf("X-Trino-User on cancel = %q, want %q", users[0], testUser)
	}
}

func TestExecuteCancelsQueryWhenJobIsCanceledBetweenPolls(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	polls := 0
	f := newCancelableTrino(t, func(w http.ResponseWriter, _ *http.Request, nextUri string) {
		if polls++; polls == 3 {
			cancel()
		}
		fmt.Fprintf(w, `{"nextUri":"%s","stats":{"state":"RUNNING"}}`, nextUri)
	})

	if _, err := execute(ctx, f); !errors.Is(err, context.Canceled) {
		t.Fatalf("Execute error = %v, want context.Canceled", err)
	}
	assertCanceledOnce(t, f, `/v1/statement/executing/q1/slug/2`)
}

func TestExecuteCancelsQueuedQueryWhenPollIsInFlight(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// trino holds the poll open while the query waits in its resource group
	f := newCancelableTrino(t, func(_ http.ResponseWriter, r *http.Request, _ string) {
		cancel()
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	})

	if _, err := execute(ctx, f); !errors.Is(err, context.Canceled) {
		t.Fatalf("Execute error = %v, want context.Canceled", err)
	}
	assertCanceledOnce(t, f, `/v1/statement/queued/q1/slug/1`)
}

func TestExecuteCancelsQueryWhenPollFails(t *testing.T) {
	f := newCancelableTrino(t, func(w http.ResponseWriter, _ *http.Request, _ string) {
		http.Error(w, `bad gateway`, http.StatusBadGateway)
	})

	if _, err := execute(context.Background(), f); err == nil {
		t.Fatal("Execute succeeded, want the poll error")
	}
	assertCanceledOnce(t, f, `/v1/statement/queued/q1/slug/1`)
}

func TestExecuteDoesNotCancelFinishedQuery(t *testing.T) {
	f := newCancelableTrino(t, func(w http.ResponseWriter, _ *http.Request, _ string) {
		fmt.Fprint(w, `{"columns":[{"name":"c","type":"integer"}],"data":[[1]],"stats":{"state":"FINISHED"}}`)
	})

	j, err := execute(context.Background(), f)
	if err != nil {
		t.Fatalf("Execute error = %v", err)
	}
	if j.Result == nil || len(j.Result.Data) != 1 {
		t.Fatalf("result = %+v, want one row", j.Result)
	}
	if deletes, _ := f.canceled(); len(deletes) != 0 {
		t.Errorf("DELETE calls = %v, want none", deletes)
	}
}
