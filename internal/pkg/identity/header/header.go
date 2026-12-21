// Package header is the identity plugin that takes the caller's user name from a request header.
//
// It verifies nothing: it trusts whatever the header says. It's only safe when heimdall can be
// reached solely through a secure reverse proxy that authenticates every caller and sets this
// header itself, overwriting any value the client sent. See plugins/identity/header/README.md.
package header

import (
	"errors"
	"net/http"

	"github.com/patterninc/heimdall/pkg/plugin"
)

var ErrNoHeader = errors.New(`header: the name of the header to read is required`)

// Plugin registers this plugin as identity.header.
var Plugin = plugin.IdentityPlugin(`header`, New)

// Identity reads the user name from the configured header.
type Identity struct {
	Header string `yaml:"header"`
}

func New() *Identity {
	return &Identity{}
}

// Init rejects an empty header name, which would make every caller anonymous.
func (i *Identity) Init() error {
	if i.Header == `` {
		return ErrNoHeader
	}
	return nil
}

// GetUser returns the header's value; a request without it is anonymous.
func (i *Identity) GetUser(r *http.Request) (string, error) {
	return r.Header.Get(i.Header), nil
}
