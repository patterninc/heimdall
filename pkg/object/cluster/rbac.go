package cluster

import (
	"context"
	"errors"
	"fmt"
)

// OnDeny is what a cluster does when one of its rbacs denies a query, or can't check it.
type OnDeny string

const (
	// OnDenyWarn runs the query anyway and reports the denial: the default, and a dry run before block.
	OnDenyWarn OnDeny = `warn`
	// OnDenyBlock refuses the query: the job fails and the query is never sent.
	OnDenyBlock OnDeny = `block`
)

var (
	ErrRBACNameRequired = errors.New(`rbac name is required`)
	// ErrRBACEntryEmpty: a list item with nothing in it (`-` or `- null`), which YAML decodes as nil.
	ErrRBACEntryEmpty = errors.New(`rbac entry is empty`)
	// ErrQueryDenied: an rbac denied the query. CheckQuery wraps it with the rbac and the user.
	ErrQueryDenied = errors.New(`query denied`)
)

// AccessChecker is a built rbac: it decides whether a user's query may run. It's
// plugin.AccessChecker, declared here because package plugin imports this one.
type AccessChecker interface {
	HasAccess(ctx context.Context, user, query string) (bool, error)
}

// RBAC is one rbac a cluster checks its queries against, and what to do when it denies one:
//
//	rbac:
//	  - name: lake           # required: an rbac from the top-level rbac: list
//	    on_deny: block       # optional: warn (the default) or block
//	  - name: audit
type RBAC struct {
	Name          string              `yaml:"name" json:"name"`
	OnDeny        OnDeny              `yaml:"on_deny,omitempty" json:"on_deny,omitempty"`
	AccessChecker `yaml:"-" json:"-"` // set at build, from Name
}

// Init checks the entry and applies the default on_deny.
func (r *RBAC) Init() error {

	if r.Name == `` {
		return ErrRBACNameRequired
	}

	switch r.OnDeny {
	case ``:
		r.OnDeny = OnDenyWarn
	case OnDenyWarn, OnDenyBlock:
	default:
		return fmt.Errorf("rbac %s: on_deny %q: want %s or %s", r.Name, r.OnDeny, OnDenyWarn, OnDenyBlock)
	}

	return nil

}

// CheckQuery runs user's query past each of the cluster's rbacs, in order. When an rbac denies the
// query, or can't check it, its on_deny decides: block returns that as err, and the query must not
// run; warn adds it to warnings, and the query runs. An empty query, or a cluster without rbacs, has
// nothing to check.
func (c *Cluster) CheckQuery(ctx context.Context, user, query string) (warnings []error, err error) {

	if query == `` {
		return nil, nil
	}

	for _, r := range c.RBACs {
		if problem := r.check(ctx, user, query); problem != nil {
			if r.OnDeny == OnDenyBlock {
				return warnings, problem
			}
			warnings = append(warnings, problem)
		}
	}

	return warnings, nil

}

// check returns why r doesn't let user run query, or nil when it does.
func (r *RBAC) check(ctx context.Context, user, query string) error {

	if r.AccessChecker == nil {
		return fmt.Errorf("rbac %s: not built", r.Name)
	}

	allowed, err := r.HasAccess(ctx, user, query)
	if err != nil {
		return fmt.Errorf("rbac %s: checking the query of user %s: %w", r.Name, user, err)
	}
	if !allowed {
		return fmt.Errorf("rbac %s: %w for user %s", r.Name, ErrQueryDenied, user)
	}

	return nil

}

// initRBACs sets each entry's defaults and checks it. An empty entry is an error, not a crash.
func initRBACs(rbacs []*RBAC) error {
	for i, r := range rbacs {
		if r == nil {
			return fmt.Errorf("rbac[%d]: %w", i, ErrRBACEntryEmpty)
		}
		if err := r.Init(); err != nil {
			return err
		}
	}
	return nil
}
