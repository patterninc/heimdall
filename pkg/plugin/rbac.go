package plugin

import (
	"context"
	"errors"
)

var ErrRBACNameRequired = errors.New(`rbac name is required`)

// AccessChecker decides whether a user's query may touch the data it reads and writes, for
// example the tables a Trino query selects from. It's what an rbac plugin implements. Clusters list
// the rbacs whose checks their queries must pass; the commands that run queries, such as trino,
// call them before running one.
//
// It is not about heimdall's own API: who may call which endpoint is the identity plugin's and
// heimdall's business, not an rbac's.
type AccessChecker interface {
	// HasAccess reports whether user may run query. Return (false, nil) for a denied query; return
	// an error only when the check itself fails, such as a query that can't be parsed.
	HasAccess(ctx context.Context, user, query string) (bool, error)
}

// RBACPlugin registers an rbac plugin. newFunc returns a new, unconfigured instance: a pointer to a
// struct with `yaml` tags. Heimdall decodes the rbac's `context:` into it and calls Init() if the
// plugin has one.
//
//	var Plugin = plugin.RBACPlugin(`ranger`, func() *Ranger { return &Ranger{} })
func RBACPlugin[T AccessChecker](name string, newFunc func() T) Plugin {
	return newPlugin(KindRBAC, name, newFunc)
}

// RBAC is one entry of the `rbacs:` config list. Clusters refer to it by name. Build turns it into
// the plugin it names, and from then on it is that plugin: r.HasAccess(ctx, user, query).
//
//	rbacs:
//	  - name: lake
//	    plugin: ranger          # or rbac.ranger
//	    context:
//	      service_name: trino
type RBAC struct {
	Name          string `yaml:"name" json:"name"`
	Config        `yaml:",inline"`
	AccessChecker `yaml:"-" json:"-"` // set by Build
}

// Resolve checks that the entry has a name, that the plugin it names exists and is an rbac plugin,
// and that its context decodes into the plugin's settings, without building it: no Init, so no I/O.
func (r *RBAC) Resolve(reg *Registry) error {
	if r.Name == `` {
		return ErrRBACNameRequired
	}
	return r.check(reg, KindRBAC)
}

// Build builds the plugin the entry names, configured with its context.
func (r *RBAC) Build(reg *Registry) (err error) {
	if r.Name == `` {
		return ErrRBACNameRequired
	}
	r.AccessChecker, err = build[AccessChecker](reg, KindRBAC, r.Config)
	return err
}
