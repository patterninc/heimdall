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
