package tests

import (
	"sync"
	"testing"

	"github.com/patterninc/heimdall/internal/pkg/rbac/ranger"
	"github.com/patterninc/heimdall/internal/pkg/rbac/ranger/mocks"
	"github.com/patterninc/heimdall/internal/pkg/sql/parser/trino"
)

// Init's ticker goroutine runs SyncState while job submissions call HasAccess: a reader sees the
// old permissions or the new ones, never a torn map (`make go-test` runs with -race).
func TestSyncStateConcurrentWithHasAccess(t *testing.T) {
	client := new(mocks.Client)
	client.On("GetUsers").Return(testDefaultUsers, nil)
	// Fresh policies on every call, as the real client returns: SyncState initializes the
	// policies it receives, so sharing one slice across syncs would race on its own.
	client.On("GetPolicies", serviceName).Return(func(string) ([]*ranger.Policy, error) {
		return getAllowAllPolicyWithDenyForUser([]string{"insert"}), nil
	})

	r := &ranger.Ranger{
		AccessReceiver: trino.NewTrinoAccessReceiver("default_catalog"),
		Client:         client,
		ServiceName:    serviceName,
	}
	if err := r.SyncState(); err != nil {
		t.Fatalf("SyncState: %v", err)
	}

	const rounds = 50
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for range rounds {
			if err := r.SyncState(); err != nil {
				t.Errorf("SyncState: %v", err)
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		for range rounds {
			ok, err := r.HasAccess(t.Context(), testUserName, "SELECT * FROM default_catalog.public.table1")
			if err != nil || !ok {
				t.Errorf("HasAccess = %v, %v; want true, nil", ok, err)
				return
			}
		}
	}()
	wg.Wait()
}
