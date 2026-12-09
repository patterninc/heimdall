// Package header is the identity plugin that takes the caller's user name, and optionally groups,
// from request headers.
//
// It verifies nothing: it trusts whatever the headers say. It's only safe when heimdall can be
// reached solely through a secure reverse proxy that authenticates every caller and sets these
// headers itself, overwriting any value the client sent. See plugins/identity/header/README.md.
package header

import (
	"errors"
	"net/http"
	"strings"

	"github.com/babourine/x/pkg/set"

	"github.com/patterninc/heimdall/pkg/plugin"
)

var ErrNoHeader = errors.New(`header: user_header, the name of the header to read, is required`)

// Plugin registers this plugin as identity.header.
var Plugin = plugin.IdentityPlugin(`header`, New)

// Identity reads the user name, and optionally the groups, from the configured headers.
type Identity struct {
	UserHeader   string `yaml:"user_header"`
	GroupsHeader string `yaml:"groups_header"` // optional: without it every caller has no groups
}

func New() *Identity {
	return &Identity{}
}

// Init rejects an empty user header name, which would make every caller anonymous.
func (i *Identity) Init() error {
	if i.UserHeader == `` {
		return ErrNoHeader
	}
	return nil
}

// Identify returns the caller the headers name; a request without the user header is anonymous.
// Groups are comma-separated; repeated group headers are merged, and blank items are dropped.
func (i *Identity) Identify(r *http.Request) (plugin.Caller, error) {
	user := r.Header.Get(i.UserHeader)
	if user == `` || i.GroupsHeader == `` {
		return plugin.Caller{User: user}, nil
	}
	groups := set.Set[string]{}
	for _, value := range r.Header.Values(i.GroupsHeader) {
		for _, g := range strings.Split(value, `,`) {
			if g = strings.TrimSpace(g); g != `` {
				groups.Add(g)
			}
		}
	}
	return plugin.Caller{User: user, Groups: groups}, nil
}
