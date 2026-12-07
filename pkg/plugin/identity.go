package plugin

import (
	"net/http"
)

// Identifier identifies the caller of every request heimdall serves, on every route. It's what an
// identity plugin implements.
type Identifier interface {
	// GetUser returns the caller's user name.
	//
	// A request without credentials is not an error: return ("", nil) and heimdall treats it as
	// anonymous (reads allowed, writes rejected). A proxy in front of heimdall may deliberately
	// pass some paths without authenticating them, /metrics for example. Return an error only when
	// credentials are present but can't be verified; heimdall then rejects the request with 401.
	GetUser(r *http.Request) (string, error)
}

// Identity is the `identity:` config section. Build turns it into the plugin it names, and from
// then on it is that plugin: h.Identity.GetUser(r).
type Identity struct {
	Config     `yaml:",inline"`
	Identifier `yaml:"-" json:"-"` // set by Build
}

// Resolve checks that the plugin the section names exists, is an identity plugin, and that the
// section's context decodes into its settings, without building it: no Init, so no I/O.
func (i *Identity) Resolve(r *Registry) error {
	return i.check(r, KindIdentity)
}

// Build builds the plugin the section names, configured with its context.
func (i *Identity) Build(r *Registry) (err error) {
	i.Identifier, err = build[Identifier](r, KindIdentity, i.Config)
	return err
}
