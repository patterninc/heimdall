package heimdall

import (
	"context"
	"net/http"
	"time"

	"github.com/hladush/go-telemetry/pkg/telemetry"

	"github.com/patterninc/heimdall/pkg/plugin"
)

type callerKeyType struct{}

// callerKey holds the request's plugin.Caller in its context.
var callerKey callerKeyType

var (
	authMethod = telemetry.NewMethod("auth", "auth middleware")
)

func (h *Heimdall) auth(next http.Handler) http.Handler {
	// start latency timer
	defer authMethod.RecordLatency(time.Now())

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// auth request count
		authMethod.CountRequest()

		// let's get the caller from the identity plugin; with no plugin every request is anonymous
		var caller plugin.Caller
		if h.Identity != nil {
			var err error
			if caller, err = h.Identity.Identify(r); err != nil {
				// credentials were present but rejected: fail closed on every route. The plugin's
				// error stays in our logs; the client only learns it wasn't identified.
				authMethod.LogAndCountError(err)
				writeAPIError(w, ErrNoCaller, nil)
				return
			}
		}

		// pass the chain, with the caller in the request's context
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), callerKey, caller)))

	})
}

// getCaller returns the caller the auth middleware found; anonymous outside it.
func getCaller(ctx context.Context) plugin.Caller {
	caller, _ := ctx.Value(callerKey).(plugin.Caller)
	return caller
}

func getUsername(r *http.Request) string {
	return getCaller(r.Context()).User
}
