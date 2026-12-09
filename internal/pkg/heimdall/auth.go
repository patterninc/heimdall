package heimdall

import (
	"context"
	"net/http"
	"time"

	"github.com/patterninc/heimdall/pkg/plugin"
)

type callerKeyType struct{}

// callerKey holds the request's plugin.Caller in its context.
var callerKey callerKeyType

var (
	telemetryHeimdallIdentify = telemetryPackage.Method(`heimdallIdentify`)
)

func (h *Heimdall) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {

		caller, err := h.identify(r)
		if err != nil {
			// credentials were present but rejected: fail closed on every route. The client only
			// learns it wasn't identified.
			writeAPIError(w, ErrNoCaller, nil)
			return
		}

		// pass the chain, with the caller in the request's context
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), callerKey, caller)))

	})
}

// identify asks the identity plugin who made r; with no plugin every request is anonymous.
func (h *Heimdall) identify(r *http.Request) (plugin.Caller, error) {

	defer telemetryHeimdallIdentify.Latency(time.Now())

	if h.Identity == nil {
		telemetryHeimdallIdentify.Success()

		return plugin.Caller{}, nil
	}

	caller, err := h.Identity.Identify(r)
	if err != nil {
		telemetryHeimdallIdentify.Error("identify")
		return plugin.Caller{}, err
	}

	telemetryHeimdallIdentify.Success()

	return caller, nil

}

// getCaller returns the caller the auth middleware found; anonymous outside it.
func getCaller(ctx context.Context) plugin.Caller {
	caller, _ := ctx.Value(callerKey).(plugin.Caller)
	return caller
}

func getUsername(r *http.Request) string {
	return getCaller(r.Context()).User
}
