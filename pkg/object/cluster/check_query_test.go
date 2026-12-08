package cluster

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// verdict is an rbac that answers every query the same way, and counts the queries it saw.
type verdict struct {
	allowed bool
	err     error
	calls   int
}

func (v *verdict) HasAccess(context.Context, string, string) (bool, error) {
	v.calls++
	return v.allowed, v.err
}

var (
	allow   = func() *verdict { return &verdict{allowed: true} }
	deny    = func() *verdict { return &verdict{} }
	failing = func() *verdict { return &verdict{err: errors.New(`cannot parse`)} }
)

func rbac(name string, onDeny OnDeny, v *verdict) *RBAC {
	return &RBAC{Name: name, OnDeny: onDeny, AccessChecker: v}
}

// Each rbac's on_deny decides what its denial, or its failure to check, does to the query.
func TestCheckQuery(t *testing.T) {
	tests := []struct {
		name         string
		rbacs        []*RBAC
		query        string
		wantErr      string // empty: the query may run
		wantWarnings []string
	}{
		{`no rbacs`, nil, `select 1`, ``, nil},
		{`allowed`, []*RBAC{rbac(`lake`, OnDenyBlock, allow())}, `select 1`, ``, nil},
		{`denied, block`, []*RBAC{rbac(`lake`, OnDenyBlock, deny())}, `select 1`, `rbac lake: query denied for user alice`, nil},
		{`denied, warn`, []*RBAC{rbac(`lake`, OnDenyWarn, deny())}, `select 1`, ``, []string{`rbac lake: query denied for user alice`}},
		{`check fails, block`, []*RBAC{rbac(`lake`, OnDenyBlock, failing())}, `select 1`, `rbac lake: checking the query of user alice: cannot parse`, nil},
		{`check fails, warn`, []*RBAC{rbac(`lake`, OnDenyWarn, failing())}, `select 1`, ``, []string{`rbac lake: checking the query of user alice: cannot parse`}},
		{`not built, block`, []*RBAC{{Name: `lake`, OnDeny: OnDenyBlock}}, `select 1`, `rbac lake: not built`, nil},
		{`warn, then block`, []*RBAC{rbac(`lake`, OnDenyWarn, deny()), rbac(`pond`, OnDenyBlock, deny())}, `select 1`,
			`rbac pond: query denied for user alice`, []string{`rbac lake: query denied for user alice`}},
		{`two warnings`, []*RBAC{rbac(`lake`, OnDenyWarn, deny()), rbac(`pond`, OnDenyWarn, deny())}, `select 1`, ``,
			[]string{`rbac lake: query denied for user alice`, `rbac pond: query denied for user alice`}},
		{`empty query, block`, []*RBAC{rbac(`lake`, OnDenyBlock, deny())}, ``, ``, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &Cluster{RBACs: tt.rbacs}
			warnings, err := c.CheckQuery(t.Context(), `alice`, tt.query)

			if tt.wantErr == `` && err != nil {
				t.Errorf("err = %v, want nil", err)
			}
			if tt.wantErr != `` && (err == nil || err.Error() != tt.wantErr) {
				t.Errorf("err = %v, want %q", err, tt.wantErr)
			}

			var got []string
			for _, w := range warnings {
				got = append(got, w.Error())
			}
			if strings.Join(got, "\n") != strings.Join(tt.wantWarnings, "\n") {
				t.Errorf("warnings = %q, want %q", got, tt.wantWarnings)
			}
		})
	}
}

// A blocking denial stops the check: later rbacs aren't asked. The error matches ErrQueryDenied.
func TestCheckQueryStopsAtBlock(t *testing.T) {
	later := allow()
	c := &Cluster{RBACs: []*RBAC{rbac(`lake`, OnDenyBlock, deny()), rbac(`pond`, OnDenyWarn, later)}}

	_, err := c.CheckQuery(t.Context(), `alice`, `select 1`)
	if !errors.Is(err, ErrQueryDenied) {
		t.Errorf("err = %v, want ErrQueryDenied", err)
	}
	if later.calls != 0 {
		t.Errorf("pond was asked %d times after lake blocked, want 0", later.calls)
	}
}
