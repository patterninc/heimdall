package tests

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/patterninc/heimdall/internal/pkg/rbac/ranger"
	"github.com/patterninc/heimdall/internal/pkg/rbac/ranger/mocks"
	"github.com/patterninc/heimdall/internal/pkg/sql/parser/trino"
	"github.com/patterninc/heimdall/test/pkg/telemetrytest"
)

const (
	rangerUsers    = `heimdall_ranger_users`
	rangerPolicies = `heimdall_ranger_policies`
	rangerLastSync = `heimdall_ranger_last_sync_timestamp_seconds`
	methodErrors   = `heimdall_method_counter_errors_total`
)

// syncedRanger is a Ranger for service whose client returns users and policies, or fails with
// policiesErr / usersErr.
func syncedRanger(service string, users map[string]*ranger.User, policies []*ranger.Policy, policiesErr, usersErr error) *ranger.Ranger {
	client := new(mocks.Client)
	client.On("GetPolicies", service).Return(policies, policiesErr)
	client.On("GetUsers").Return(users, usersErr)
	return &ranger.Ranger{AccessReceiver: trino.NewTrinoAccessReceiver(`default_catalog`), Client: client, ServiceName: service}
}

func usersNamed(names ...string) map[string]*ranger.User {
	users := map[string]*ranger.User{}
	for _, n := range names {
		users[n] = &ranger.User{Name: n}
	}
	return users
}

// disabled policies: counted as received, skipped by the sync
func disabledPolicies(n int) []*ranger.Policy {
	policies := make([]*ranger.Policy, n)
	for i := range policies {
		policies[i] = &ranger.Policy{}
	}
	return policies
}

// Each Ranger service keeps its own counts: with two rbacs on different services, neither
// overwrites the other's, and each has the time of its own last sync.
func TestSyncStateGaugesPerService(t *testing.T) {

	telemetrytest.Start(t)
	start := float64(time.Now().Unix())

	a := syncedRanger(`gauges_a`, usersNamed(`u1`, `u2`), disabledPolicies(3), nil, nil)
	b := syncedRanger(`gauges_b`, usersNamed(`u1`), disabledPolicies(5), nil, nil)
	for _, r := range []*ranger.Ranger{a, b} {
		if err := r.SyncState(); err != nil {
			t.Fatalf("%s: SyncState: %v", r.ServiceName, err)
		}
	}

	for _, tt := range []struct {
		service         string
		users, policies float64
	}{
		{`gauges_a`, 2, 3},
		{`gauges_b`, 1, 5},
	} {
		if got := telemetrytest.Value(t, rangerUsers, `service`, tt.service); got != tt.users {
			t.Errorf("%s users = %v, want %v", tt.service, got, tt.users)
		}
		if got := telemetrytest.Value(t, rangerPolicies, `service`, tt.service); got != tt.policies {
			t.Errorf("%s policies = %v, want %v", tt.service, got, tt.policies)
		}
		if got := telemetrytest.Value(t, rangerLastSync, `service`, tt.service); got < start {
			t.Errorf("%s last sync = %v, want >= %v", tt.service, got, start)
		}
	}

}

// A sync that fails counts its marker and leaves the service's gauges as the last good sync left
// them: an outage must not look like every policy was deleted.
func TestSyncStateFailureKeepsGauges(t *testing.T) {

	telemetrytest.Start(t)

	badPolicy := &ranger.Policy{IsEnabled: true, Resources: &ranger.Resource{
		Catalog: &ranger.ResourceField{RawValues: []string{`a*b`}}, // '*' only at the end
		Schema:  &ranger.ResourceField{RawValues: []string{`*`}},
		Table:   &ranger.ResourceField{RawValues: []string{`*`}},
	}}

	for _, tt := range []struct {
		name, service, marker string
		failing               *ranger.Ranger
	}{
		{`policies`, `fail_policies`, `policies`, syncedRanger(`fail_policies`, nil, nil, errors.New(`ranger down`), nil)},
		{`users`, `fail_users`, `users`, syncedRanger(`fail_users`, nil, disabledPolicies(1), nil, errors.New(`ranger down`))},
		{`policy init`, `fail_init`, `policy_init`, syncedRanger(`fail_init`, usersNamed(`u1`), []*ranger.Policy{badPolicy}, nil, nil)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if err := syncedRanger(tt.service, usersNamed(`u1`, `u2`), disabledPolicies(4), nil, nil).SyncState(); err != nil {
				t.Fatalf("good sync: %v", err)
			}
			lastSync := telemetrytest.Value(t, rangerLastSync, `service`, tt.service)
			labels := []string{`method`, `rangerSyncState`, `error`, tt.marker}
			before := telemetrytest.Value(t, methodErrors, labels...)

			if err := tt.failing.SyncState(); err == nil {
				t.Fatal("SyncState succeeded")
			}

			if got := telemetrytest.Value(t, methodErrors, labels...) - before; got != 1 {
				t.Errorf("%s%v went up by %v, want 1", methodErrors, labels, got)
			}
			if got := telemetrytest.Value(t, rangerUsers, `service`, tt.service); got != 2 {
				t.Errorf("users = %v, want the last good sync's 2", got)
			}
			if got := telemetrytest.Value(t, rangerPolicies, `service`, tt.service); got != 4 {
				t.Errorf("policies = %v, want the last good sync's 4", got)
			}
			if got := telemetrytest.Value(t, rangerLastSync, `service`, tt.service); got != lastSync {
				t.Errorf("last sync = %v, want the good sync's %v", got, lastSync)
			}
		})
	}

}

// Pulling users records the batch's outcome, not only each page's. A server that ignores paging
// (it answers every request with the same page) ends the pull instead of looping forever.
func TestGetUsersCountsBatchSuccess(t *testing.T) {

	telemetrytest.Start(t)

	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Write([]byte(`{"startIndex":0,"resultSize":1,"vXUsers":[{"name":"u1"}]}`))
	}))
	defer srv.Close()

	labels := []string{`service`, `batch`, `tag`, `ok`}
	before := telemetrytest.Value(t, `heimdall_ranger_batch_request_counter_success_total`, labels...)

	users, err := ranger.NewClient(`batch`, srv.URL, `test-user`, `test-pass`).GetUsers()
	if err != nil || len(users) != 1 {
		t.Fatalf("GetUsers = %v, %v; want one user", users, err)
	}
	if n := requests.Load(); n > 2 {
		t.Errorf("%d requests to a server that ignores paging, want at most 2", n)
	}

	if got := telemetrytest.Value(t, `heimdall_ranger_batch_request_counter_success_total`, labels...) - before; got != 1 {
		t.Errorf("batch successes went up by %v, want 1", got)
	}

}
