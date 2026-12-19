package ecs

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ecs"
)

// stopFake answers ListTasks with one task per startedBy value, and StopTask with success, or with
// a client error for the tasks in refuse. It records which tasks it was asked to stop.
func stopFake(t *testing.T, refuse ...string) (*ecs.Client, func() []string) {

	var mu sync.Mutex
	var stopped []string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input map[string]any
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")

		switch target := r.Header.Get("X-Amz-Target"); {
		case strings.HasSuffix(target, ".ListTasks"):
			json.NewEncoder(w).Encode(map[string]any{"taskArns": []string{"arn-" + input["startedBy"].(string)}})
		case strings.HasSuffix(target, ".StopTask"):
			task := input["task"].(string)
			mu.Lock()
			stopped = append(stopped, task)
			mu.Unlock()
			if slices.Contains(refuse, task) {
				w.WriteHeader(http.StatusBadRequest)
				json.NewEncoder(w).Encode(map[string]any{"__type": "ClientException", "message": "refused"})
				return
			}
			json.NewEncoder(w).Encode(map[string]any{})
		default:
			t.Errorf("unexpected ECS call %s", target)
		}
	}))
	t.Cleanup(server.Close)

	client := ecs.New(ecs.Options{Region: "us-west-2", BaseEndpoint: aws.String(server.URL), Credentials: aws.AnonymousCredentials{}})
	return client, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(stopped)
	}

}

// Cleanup reports a task it couldn't stop, so the janitor retries instead of ending a job whose task
// may still run, and it still tries every other task first.
func TestStopJobTasks(t *testing.T) {

	const job = "job1"
	task := func(n string) string { return "arn-" + startedByPrefix + job + "-" + n }

	tests := []struct {
		name    string
		refuse  []string
		wantErr string // `` for success
	}{
		{`every task stops`, nil, ``},
		{`one task refuses to stop`, []string{task("0")}, `failed to stop task ` + task("0")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client, stopped := stopFake(t, tt.refuse...)

			err := stopJobTasks(context.Background(), client, "cluster", job, 2)
			switch {
			case tt.wantErr == `` && err != nil:
				t.Errorf("got %v, want no error", err)
			case tt.wantErr != `` && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Errorf("got %v, want an error containing %q", err, tt.wantErr)
			}
			if got, want := stopped(), []string{task("0"), task("1")}; !slices.Equal(got, want) {
				t.Errorf("asked to stop %v, want every task: %v", got, want)
			}
		})
	}

}
