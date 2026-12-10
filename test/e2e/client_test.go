// Package e2e tests the heimdall HTTP API end to end, as a black box, against a running
// stack (make docker-up, then make test-e2e). Tests skip unless HEIMDALL_E2E_BASE_URL is set.
package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	baseURLEnvVar = `HEIMDALL_E2E_BASE_URL`
	apiPrefix     = `/api/v1`
	userHeader    = `X-Heimdall-User`
	groupsHeader  = `X-Heimdall-Groups`
	testUser      = `e2e@heimdall`

	// admins from configs/local.yaml
	adminUser  = `admin@heimdall`
	adminGroup = `heimdall-admins`

	// ids from configs/local.yaml, loaded into the database at startup
	pingCommandID      = `ping-0.0.1`
	localhostClusterID = `localhost-0.0.1`
	drainClusterID     = `drain-0.0.1`      // only ping-drain-0.0.1 runs on it; tests may set it INACTIVE
	drainCommandID     = `ping-drain-0.0.1` // runs only on drain-0.0.1; tests may set it INACTIVE

	jobTimeout      = 90 * time.Second
	pollInterval    = 2 * time.Second
	statusCacheWait = 15 * time.Second // upper bound for a catalog status change to reach routing
	requestTimeout  = 30 * time.Second
	probeTimeout    = 5 * time.Second
)

// reachable checks once per run that the stack answers, so an unreachable stack fails with
// one clear message instead of a connection error in every test.
var reachable = sync.OnceValue(func() error {
	baseURL := strings.TrimRight(os.Getenv(baseURLEnvVar), `/`)
	resp, err := (&http.Client{Timeout: probeTimeout}).Get(baseURL + apiPrefix + `/commands`)
	if err != nil {
		return fmt.Errorf("can't reach %s: stack down (make docker-up), or running inside the "+
			"sandbox (restart the session after editing excludedCommands): %w", baseURL, err)
	}
	resp.Body.Close()
	return nil
})

// terminal job statuses, as the API spells them
var terminalStatuses = map[string]bool{
	`SUCCEEDED`: true,
	`FAILED`:    true,
	`KILLED`:    true,
	`CANCELED`:  true,
}

// client calls the API as a given user, in the given groups; an empty user sends no caller header.
type client struct {
	baseURL string
	user    string
	groups  string // comma-separated; empty sends no groups header
	http    *http.Client
}

// jobResponse holds the job fields the tests look at.
type jobResponse struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	User       string `json:"user"`
	Status     string `json:"status"`
	Error      string `json:"error"`
	CanceledBy string `json:"canceled_by"`
}

// objectResponse holds the command and cluster fields the tests look at.
type objectResponse struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Version string `json:"version"`
	Status  string `json:"status"`
}

// listResponse is the envelope of the list endpoints (/commands, /clusters, /jobs).
type listResponse[T any] struct {
	Data       []T    `json:"data"`
	HasMore    bool   `json:"has_more"`
	NextCursor string `json:"next_cursor"`
}

// errorResponse is the body of every API error.
type errorResponse struct {
	Error string `json:"error"`
	ID    string `json:"id"`
}

// newClient returns a client for testUser, or skips the test when no stack is configured.
func newClient(t *testing.T) *client {
	t.Helper()
	baseURL := os.Getenv(baseURLEnvVar)
	if baseURL == `` {
		t.Skipf("%s is not set; run make docker-up, then make test-e2e", baseURLEnvVar)
	}
	if err := reachable(); err != nil {
		t.Fatal(err)
	}
	return &client{
		baseURL: strings.TrimRight(baseURL, `/`),
		user:    testUser,
		http:    &http.Client{Timeout: requestTimeout},
	}
}

// as returns a copy of c that calls the API as user ("" for no caller header), in no groups.
func (c *client) as(user string) *client {
	cp := *c
	cp.user, cp.groups = user, ``
	return &cp
}

// inGroups returns a copy of c whose caller is in the given groups.
func (c *client) inGroups(groups ...string) *client {
	cp := *c
	cp.groups = strings.Join(groups, `,`)
	return &cp
}

// do sends a request to an API path (without the /api/v1 prefix) and returns the status and body.
func (c *client) do(t *testing.T, method, path string, body any) (int, []byte) {
	t.Helper()
	status, _, data := c.doWithHeader(t, method, path, body, ``)
	return status, data
}

// doWithHeader is do that also returns one response header's value (header may be empty).
func (c *client) doWithHeader(t *testing.T, method, path string, body any, header string) (int, string, []byte) {
	t.Helper()

	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal %s %s body: %v", method, path, err)
		}
		reader = bytes.NewReader(data)
	}

	req, err := http.NewRequest(method, c.baseURL+apiPrefix+path, reader)
	if err != nil {
		t.Fatalf("new request %s %s: %v", method, path, err)
	}
	if body != nil {
		req.Header.Set(`Content-Type`, `application/json`)
	}
	if c.user != `` {
		req.Header.Set(userHeader, c.user)
	}
	if c.groups != `` {
		req.Header.Set(groupsHeader, c.groups)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s %s response: %v", method, path, err)
	}
	var value string
	if header != `` {
		value = resp.Header.Get(header)
	}
	return resp.StatusCode, value, data
}

// mustDo is do that fails the test unless the response status is want.
func (c *client) mustDo(t *testing.T, method, path string, body any, want int) []byte {
	t.Helper()
	got, data := c.do(t, method, path, body)
	if got != want {
		t.Fatalf("%s %s: status %d, want %d; body: %s", method, path, got, want, data)
	}
	return data
}

// decode unmarshals a response body into T, failing the test on error.
func decode[T any](t *testing.T, data []byte) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatalf("decode %T: %v; body: %s", v, err, data)
	}
	return v
}

// uniqueName returns a job name that won't collide with earlier runs against the same database.
func uniqueName(t *testing.T) string {
	return fmt.Sprintf("e2e-%s-%d", strings.ReplaceAll(t.Name(), `/`, `-`), time.Now().UnixNano())
}

// pathName turns an API path into a subtest name: "/job/statuses" -> "job/statuses", so -run
// patterns don't need a double slash.
func pathName(path string) string {
	return strings.TrimPrefix(path, `/`)
}

// pingJob is the body of an async ping job on the local cluster.
func pingJob(name string) map[string]any {
	return map[string]any{
		`name`:             name,
		`version`:          `0.0.1`,
		`command_criteria`: []string{`type:ping`},
		`cluster_criteria`: []string{`type:localhost`},
	}
}

// shellJob is the body of a job for one of the shell e2e fixtures in configs/local.yaml
// (type:sleep, type:echo-sync); args become the shell command's arguments.
func shellJob(name, commandType string, args ...string) map[string]any {
	return map[string]any{
		`name`:             name,
		`version`:          `0.0.1`,
		`command_criteria`: []string{`type:` + commandType},
		`cluster_criteria`: []string{`type:localhost`},
		`context`:          map[string]any{`arguments`: args},
	}
}

// submitJob submits a job and returns the API's response to the submit.
func (c *client) submitJob(t *testing.T, body map[string]any) jobResponse {
	t.Helper()
	j := decode[jobResponse](t, c.mustDo(t, http.MethodPost, `/job`, body, http.StatusOK))
	if j.ID == `` {
		t.Fatalf("job submit returned no id: %+v", j)
	}
	return j
}

// submitPing submits an async ping job and returns the API's response to the submit.
func (c *client) submitPing(t *testing.T) jobResponse {
	t.Helper()
	return c.submitJob(t, pingJob(uniqueName(t)))
}

// waitForJob polls a job's status until it is terminal and returns that status.
func (c *client) waitForJob(t *testing.T, id string) jobResponse {
	t.Helper()
	return c.waitUntil(t, id, jobTimeout, func(status string) bool { return terminalStatuses[status] })
}

// waitForStatus polls a job's status until it is want, failing if the job ends in another status.
func (c *client) waitForStatus(t *testing.T, id, want string, timeout time.Duration) jobResponse {
	t.Helper()
	j := c.waitUntil(t, id, timeout, func(status string) bool { return status == want || terminalStatuses[status] })
	if j.Status != want {
		t.Fatalf("job %s ended as %s (%s), want %s", id, j.Status, j.Error, want)
	}
	return j
}

// waitUntil polls a job's status until done(status) is true or the timeout passes.
func (c *client) waitUntil(t *testing.T, id string, timeout time.Duration, done func(status string) bool) jobResponse {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		j := decode[jobResponse](t, c.mustDo(t, http.MethodGet, `/job/`+id+`/status`, nil, http.StatusOK))
		if done(j.Status) {
			return j
		}
		if time.Now().After(deadline) {
			t.Fatalf("job %s still %q after %s", id, j.Status, timeout)
		}
		time.Sleep(pollInterval)
	}
}

// getWithRetry retries a GET until it returns 200. Job files are archived in the background
// after the job finishes, so they can lag the terminal status by a moment.
func (c *client) getWithRetry(t *testing.T, path string) []byte {
	t.Helper()
	var (
		status int
		data   []byte
	)
	for range 10 {
		if status, data = c.do(t, http.MethodGet, path, nil); status == http.StatusOK {
			return data
		}
		time.Sleep(time.Second)
	}
	t.Fatalf("GET %s: status %d after retries; body: %s", path, status, data)
	return nil
}
