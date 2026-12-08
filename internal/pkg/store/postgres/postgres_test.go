package postgres

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/babourine/x/pkg/set"

	"github.com/patterninc/heimdall/pkg/object/status"
	"github.com/patterninc/heimdall/pkg/plugin"
	"github.com/patterninc/heimdall/test/pkg/testdb"
)

var idCounter atomic.Int64

// openStore returns a store on the test database. It skips the test when HEIMDALL_TEST_DATABASE
// is not set.
func openStore(t *testing.T) plugin.Storer {
	t.Helper()
	return New(&Database{ConnectionString: testdb.DSN(t)})
}

// uniqueID returns a short id that no other test or run has used: command and cluster ids are
// varchar(32), and the test database is shared by every test binary in a run.
func uniqueID(prefix string) string {
	return fmt.Sprintf("%s-%s%d", prefix, strconv.FormatInt(time.Now().UnixNano(), 36), idCounter.Add(1))
}

// sorted returns a set's items in order (nil for a nil set), so sets compare with reflect.DeepEqual.
func sorted(s *set.Set[string]) []string {
	if s == nil {
		return nil
	}
	return slices.Sorted(slices.Values(s.Slice()))
}

func tags(items ...string) *set.Set[string] {
	return set.New(items)
}

func TestNotFound(t *testing.T) {

	other := errors.New(`connection reset`)

	tests := []struct {
		name         string
		err          error
		wantNotFound bool
		wantMessage  string
	}{
		{`no rows`, sql.ErrNoRows, true, `not found: command c1`},
		{`wrapped no rows`, fmt.Errorf("scan: %w", sql.ErrNoRows), true, `not found: command c1`},
		{`other error`, other, false, `connection reset`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := notFound(tt.err, `command`, `c1`)
			if got := errors.Is(err, plugin.ErrNotFound); got != tt.wantNotFound {
				t.Errorf("errors.Is(ErrNotFound) = %v, want %v (err %v)", got, tt.wantNotFound, err)
			}
			if !tt.wantNotFound && err != tt.err {
				t.Errorf("got %v, want the error unchanged", err)
			}
			if err.Error() != tt.wantMessage {
				t.Errorf("message %q, want %q", err.Error(), tt.wantMessage)
			}
		})
	}

}

// TestIntArray checks the int[] parameter the list queries filter on. No statuses must still be
// an empty array, not NULL: the queries test cardinality($n) = 0, which is NULL for NULL.
func TestIntArray(t *testing.T) {

	tests := []struct {
		name string
		ids  []status.Status
		want driver.Value
	}{
		{`none`, nil, `{}`},
		{`empty`, []status.Status{}, `{}`},
		{`some`, []status.Status{status.Active, status.Deleted}, `{1,3}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := intArray(tt.ids).(driver.Valuer).Value()
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}

}
