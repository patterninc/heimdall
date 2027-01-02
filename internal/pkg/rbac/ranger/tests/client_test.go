package tests

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/patterninc/heimdall/internal/pkg/rbac/ranger"
	"github.com/patterninc/heimdall/internal/pkg/sql/parser/trino"
	"github.com/patterninc/heimdall/test/pkg/telemetrytest"
)

const (
	requestSuccess = `heimdall_ranger_request_counter_success_total`
	requestErrors  = `heimdall_ranger_request_counter_errors_total`
)

// newClient is a Ranger client for service against a fake Ranger server.
func newClient(service, url string) ranger.Client {
	return ranger.NewClient(service, url, `test-user`, `test-pass`)
}

// A Ranger server can cap pages below the size heimdall asks for. GetUsers still pulls every user:
// it moves on by the rows each page returned, and stops at the total or at an empty page.
func TestGetUsersPagesPastAServerCap(t *testing.T) {

	const total, serverCap = 5, 2

	for _, withTotal := range []bool{true, false} {
		t.Run(fmt.Sprintf("totalCount sent: %v", withTotal), func(t *testing.T) {
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if requests.Add(1) > 10 {
					http.Error(w, `too many pages`, http.StatusTeapot)
					return
				}
				start, _ := strconv.Atoi(r.URL.Query().Get(`startIndex`))
				page := map[string]any{`startIndex`: start, `pageSize`: serverCap}
				if withTotal {
					page[`totalCount`] = total
				}
				var users []map[string]string
				for i := start; i < total && i < start+serverCap; i++ {
					users = append(users, map[string]string{`name`: fmt.Sprintf(`u%d`, i)})
				}
				page[`resultSize`], page[`vXUsers`] = len(users), users
				json.NewEncoder(w).Encode(page)
			}))
			defer srv.Close()

			users, err := newClient(`paging`, srv.URL).GetUsers()
			if err != nil {
				t.Fatal(err)
			}
			if len(users) != total {
				t.Errorf("got %d users, want all %d", len(users), total)
			}
		})
	}

}

// Request metrics carry the rbac's service, so with several Ranger rbacs on-call can see which one
// is failing.
func TestRequestMetricsPerService(t *testing.T) {

	telemetrytest.Start(t)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	before := map[string]float64{}
	for _, s := range []string{`requests_a`, `requests_b`} {
		before[s] = telemetrytest.Value(t, requestSuccess, `service`, s, `tag`, `ok`)
	}

	a, b := newClient(`requests_a`, srv.URL), newClient(`requests_b`, srv.URL)
	for _, call := range []ranger.Client{a, b, b} {
		if _, err := call.GetPolicies(`trino`); err != nil {
			t.Fatal(err)
		}
	}

	for s, want := range map[string]float64{`requests_a`: 1, `requests_b`: 2} {
		if got := telemetrytest.Value(t, requestSuccess, `service`, s, `tag`, `ok`) - before[s]; got != want {
			t.Errorf("%s successes went up by %v, want %v", s, got, want)
		}
	}

}

// A response that doesn't decode is an error, not a success.
func TestGetPoliciesDecodeError(t *testing.T) {

	telemetrytest.Start(t)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`not json`))
	}))
	defer srv.Close()

	ok := []string{`service`, `decode_error`, `tag`, `ok`}
	failed := []string{`service`, `decode_error`, `error`, `decode`}
	okBefore, failedBefore := telemetrytest.Value(t, requestSuccess, ok...), telemetrytest.Value(t, requestErrors, failed...)

	if _, err := newClient(`decode_error`, srv.URL).GetPolicies(`trino`); err == nil {
		t.Fatal("GetPolicies succeeded on a body that isn't JSON")
	}

	if got := telemetrytest.Value(t, requestSuccess, ok...) - okBefore; got != 0 {
		t.Errorf("successes went up by %v, want 0", got)
	}
	if got := telemetrytest.Value(t, requestErrors, failed...) - failedBefore; got != 1 {
		t.Errorf("decode errors went up by %v, want 1", got)
	}

}

// Ranger can answer INVALID_INPUT_DATA, and heimdall has always read that as "nothing there". On
// the first sync that still means no policies. Once a sync has succeeded, it must not replace the
// good state with an empty one: every query would be denied.
func TestSyncKeepsStateOnInvalidInput(t *testing.T) {

	telemetrytest.Start(t)

	const service = `invalid_input`
	var invalid atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, `/policy`) && invalid.Load():
			http.Error(w, `{"msgDesc":"INVALID_INPUT_DATA"}`, http.StatusBadRequest)
		case strings.Contains(r.URL.Path, `/policy`):
			w.Write([]byte(`[{"isEnabled":false},{"isEnabled":false},{"isEnabled":false}]`))
		default:
			w.Write([]byte(`{"totalCount":1,"resultSize":1,"vXUsers":[{"name":"u1"}]}`))
		}
	}))
	defer srv.Close()

	tagged := []string{`service`, service, `tag`, `invalid_input`}
	taggedBefore := telemetrytest.Value(t, requestSuccess, tagged...)

	invalid.Store(true)
	first := &ranger.Ranger{ServiceName: service, Client: newClient(service, srv.URL)}
	if err := first.SyncState(); err != nil {
		t.Fatalf("first sync on INVALID_INPUT_DATA: %v, want it to succeed with no policies", err)
	}
	if got := telemetrytest.Value(t, rangerPolicies, `service`, service); got != 0 {
		t.Errorf("policies after the first sync = %v, want 0", got)
	}

	invalid.Store(false)
	r := &ranger.Ranger{ServiceName: service, Client: newClient(service, srv.URL)}
	if err := r.SyncState(); err != nil {
		t.Fatalf("good sync: %v", err)
	}
	invalid.Store(true)
	if err := r.SyncState(); err == nil {
		t.Error("sync on INVALID_INPUT_DATA after a good one succeeded, want an error")
	}
	if got := telemetrytest.Value(t, rangerPolicies, `service`, service); got != 3 {
		t.Errorf("policies = %v, want the good sync's 3 kept", got)
	}
	if got := telemetrytest.Value(t, requestSuccess, tagged...) - taggedBefore; got != 2 {
		t.Errorf("invalid_input answers counted %v, want 2", got)
	}

}

// The users side reads INVALID_INPUT_DATA like the policies side: no users on the first sync, a
// failure on later ones. Without that, every group grant would resolve to nobody.
func TestSyncKeepsGroupGrantsOnInvalidUsers(t *testing.T) {

	telemetrytest.Start(t)

	const (
		service = `invalid_users`
		query   = `select * from default_catalog.public.table1`
	)
	var invalidFrom atomic.Int32 // the first startIndex that answers INVALID_INPUT_DATA
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, `/policy`) {
			w.Write([]byte(`[{"isEnabled":true,"resources":{"catalog":{"values":["*"]},"schema":{"values":["*"]},"table":{"values":["*"]}},
				"policyItems":[{"groups":["analysts"],"accesses":[{"type":"all"}]}]}]`))
			return
		}
		start, _ := strconv.Atoi(r.URL.Query().Get(`startIndex`))
		if start >= int(invalidFrom.Load()) {
			http.Error(w, `{"msgDesc":"INVALID_INPUT_DATA"}`, http.StatusBadRequest)
			return
		}
		w.Write([]byte(`{"startIndex":0,"resultSize":1,"vXUsers":[{"name":"alice","groupNameList":["analysts"]}]}`))
	}))
	defer srv.Close()

	newRanger := func() *ranger.Ranger {
		return &ranger.Ranger{ServiceName: service, Client: newClient(service, srv.URL), AccessReceiver: trino.NewTrinoAccessReceiver(`default_catalog`)}
	}

	if err := newRanger().SyncState(); err != nil {
		t.Fatalf("first sync on INVALID_INPUT_DATA: %v, want it to succeed with no users", err)
	}
	if got := telemetrytest.Value(t, rangerUsers, `service`, service); got != 0 {
		t.Errorf("users after the first sync = %v, want 0", got)
	}

	invalidFrom.Store(1) // only the page after alice's
	r := newRanger()
	if err := r.SyncState(); err != nil {
		t.Fatalf("sync with INVALID_INPUT_DATA after the last page: %v, want it to end the pages", err)
	}

	invalidFrom.Store(0)
	labels := []string{`method`, `rangerSyncState`, `error`, `users`}
	before := telemetrytest.Value(t, methodErrors, labels...)
	if err := r.SyncState(); err == nil {
		t.Error("sync on INVALID_INPUT_DATA after a good one succeeded, want an error")
	}
	if got := telemetrytest.Value(t, methodErrors, labels...) - before; got != 1 {
		t.Errorf("%s%v went up by %v, want 1", methodErrors, labels, got)
	}
	if ok, err := r.HasAccess(t.Context(), `alice`, query); !ok || err != nil {
		t.Errorf("HasAccess = %v, %v; want alice's group grant kept", ok, err)
	}

}

// HasAccess logs its decisions as structured records, with the user as an attribute.
func TestHasAccessLogsStructured(t *testing.T) {

	var buf bytes.Buffer
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))

	r := syncedRanger(`logs`, usersNamed(), nil, nil, nil)
	if err := r.SyncState(); err != nil {
		t.Fatal(err)
	}
	buf.Reset()

	if ok, err := r.HasAccess(t.Context(), `Alice`, `select 1`); ok || err != nil {
		t.Fatalf("HasAccess = %v, %v; want denied", ok, err)
	}

	var record map[string]any
	if err := json.Unmarshal(buf.Bytes(), &record); err != nil {
		t.Fatalf("log %q: %v", buf.String(), err)
	}
	if record[`level`] != `INFO` || record[`user`] != `alice` {
		t.Errorf("log record %v, want level INFO with user alice", record)
	}

}
