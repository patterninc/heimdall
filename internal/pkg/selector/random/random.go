// Package random is the selector plugin heimdall uses by default: it picks one of the matching
// candidates uniformly at random, so traffic spreads evenly across them. See
// plugins/selector/README.md.
package random

import (
	"context"
	"crypto/rand"
	"math/big"

	"github.com/patterninc/heimdall/pkg/object/job"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// Plugin registers this plugin as selector.random.
var Plugin = plugin.SelectorPlugin(`random`, New)

// Random picks a candidate uniformly at random. It has no settings.
type Random struct{}

func New() *Random {
	return &Random{}
}

// Select returns a uniformly random index into candidates.
func (*Random) Select(_ context.Context, _ *job.Job, candidates []*plugin.Candidate) (int, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(int64(len(candidates))))
	if err != nil {
		return 0, err
	}
	return int(n.Int64()), nil
}
