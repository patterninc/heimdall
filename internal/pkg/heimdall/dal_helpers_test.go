package heimdall

import (
	"fmt"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/babourine/x/pkg/set"

	"github.com/patterninc/heimdall/test/pkg/testdb"
)

var idCounter atomic.Int64

// newDAL returns a Heimdall wired only to the test database: enough for the *_dal.go methods.
// It skips the test when HEIMDALL_TEST_DATABASE is not set.
func newDAL(t *testing.T) *Heimdall {
	t.Helper()
	return &Heimdall{Database: testdb.Open(t)}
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
