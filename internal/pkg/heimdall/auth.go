package heimdall

import (
	"context"
	"net/http"
	"time"

	"github.com/hladush/go-telemetry/pkg/telemetry"
)

type userNameType string

const (
	userNameKey userNameType = `username`
)

var (
	authMethod = telemetry.NewMethod("auth", "auth middleware")
)

func (h *Heimdall) auth(next http.Handler) http.Handler {
	// start latency timer
	defer authMethod.RecordLatency(time.Now())

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// auth request count
		authMethod.CountRequest()

		// let's get username from the identity plugin; with no plugin every request is anonymous
		username := ``
		if h.identity != nil {
			var err error
			if username, err = h.identity.GetUser(r); err != nil {
				// credentials were present but rejected: fail closed on every route. The plugin's
				// error stays in our logs; the client only learns it wasn't identified.
				authMethod.LogAndCountError(err)
				writeAPIError(w, ErrNoCaller, nil)
				return
			}
		}

		// let's write this username to request context...
		ctx := context.WithValue(r.Context(), userNameKey, username)

		// pass the chain...
		next.ServeHTTP(w, r.WithContext(ctx))

	})
}

func getUsername(r *http.Request) string {

	usernameValue := r.Context().Value(userNameKey)

	if usernameValue == nil {
		return ``
	}

	if username, ok := usernameValue.(string); ok {
		return username
	}

	return ``

}
