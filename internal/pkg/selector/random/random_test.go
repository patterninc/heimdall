package random

import (
	"testing"

	"github.com/patterninc/heimdall/pkg/plugin"
)

// Over many picks, every candidate is chosen, roughly as often as the others, and every pick is
// in range.
func TestSelectSpreadsEvenly(t *testing.T) {

	const candidates, picks = 4, 4000
	counts := make([]int, candidates)
	r := New()

	for range picks {
		i, err := r.Select(t.Context(), nil, make([]*plugin.Candidate, candidates))
		if err != nil {
			t.Fatal(err)
		}
		if i < 0 || i >= candidates {
			t.Fatalf("Select = %d, want 0..%d", i, candidates-1)
		}
		counts[i]++
	}

	// each expects 1000; 800 is more than 6 standard deviations below, so this never flakes
	for i, n := range counts {
		if n < 800 {
			t.Errorf("candidate %d picked %d of %d times, want about %d", i, n, picks, picks/candidates)
		}
	}

}
