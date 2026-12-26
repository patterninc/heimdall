package heimdall

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/babourine/x/pkg/telemetry"

	"github.com/patterninc/heimdall/pkg/plugin"
)

var (
	errAPINamesNotUnique = errors.New(`api names are not unique`)
	errAPIEntryEmpty     = errors.New(`api entry is empty`)
)

var (
	// per api entry: its own latency, and its responses by status
	telemetryHeimdallExtension = telemetryPackage.Method(`heimdallExtension`, telemetry.WithName(`api_extension`), telemetry.WithLabels([]string{`name`}))
)

// validateAPI checks the `api:` entries: each has a unique name, and a path that conflicts with
// neither a built-in route nor another entry's. ServeMux decides what conflicts, so the rules are
// exactly the ones the server routes by.
func (h *Heimdall) validateAPI() error {

	routes := h.apiMux()
	for _, pattern := range []string{apiPrefix + `/`, `/debug/pprof/`, `/`} {
		routes.Handle(pattern, http.NotFoundHandler())
	}

	names := make(map[string]bool, len(h.API))
	for i, a := range h.API {
		if a == nil {
			return fmt.Errorf("api[%d]: %w", i, errAPIEntryEmpty)
		}
		if err := a.Check(); err != nil {
			return fmt.Errorf("api[%d]: %w", i, err)
		}
		if names[a.Name] {
			return fmt.Errorf("api %s: %w", a.Name, errAPINamesNotUnique)
		}
		names[a.Name] = true
		if err := mount(routes, a.Path, http.NotFoundHandler()); err != nil {
			return fmt.Errorf("api %s: %w", a.Name, err)
		}
	}

	return nil

}

// mount registers handler at path, turning ServeMux's panic on a conflicting or invalid pattern
// into an error.
func mount(mux *http.ServeMux, path string, handler http.Handler) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("path %s: %v", path, r)
		}
	}()
	mux.Handle(path, handler)
	return nil
}

// buildExtensions asks each api plugin for its handler, once the store is built.
func (h *Heimdall) buildExtensions() error {

	host := plugin.Host{
		Store:   h.Store,
		Caller:  func(r *http.Request) plugin.Caller { return getCaller(r.Context()) },
		IsAdmin: h.Admins.has,
	}

	h.extensions = make(map[string]http.Handler, len(h.API))
	for _, a := range h.API {
		handler, err := a.Handler(host)
		if err != nil {
			return fmt.Errorf("api %s: %w", a.Name, err)
		}
		h.extensions[a.Name] = handler
	}

	return nil

}

// mountExtensions mounts each built api plugin's handler at its path, behind heimdall's own rules.
// validateAPI already checked every path against the router's, so none conflicts.
func (h *Heimdall) mountExtensions(router *http.ServeMux) {
	for _, a := range h.API {
		if handler, built := h.extensions[a.Name]; built {
			router.Handle(a.Path, h.limitRequestBody(extension(a.Name, handler)))
		}
	}
}

// extension applies the API's rules to an api plugin's handler, which it can't opt out of: an
// over-encoded path is refused (see apiHandler), an anonymous caller may only read, and every
// request is measured, tagged with its status.
func extension(name string, next http.Handler) http.Handler {

	m := telemetryHeimdallExtension.With(name)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {

		defer m.Latency(time.Now())

		recorder := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		defer func() {
			if recorder.status >= http.StatusInternalServerError {
				m.Error(strconv.Itoa(recorder.status))
				return
			}
			m.Success(strconv.Itoa(recorder.status))
		}()

		if r.URL.RawPath != `` {
			writeAPIError(recorder, fmt.Errorf("%w: path is percent-encoded where it needn't be: %s", ErrBadRequest, r.URL.EscapedPath()), nil)
			return
		}
		if getUsername(r) == `` && r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeAPIError(recorder, ErrNoCaller, nil)
			return
		}

		next.ServeHTTP(recorder, r)

	})

}

// statusRecorder remembers the status a handler wrote. Unwrap lets http.ResponseController reach
// the real writer, so streaming handlers (a reverse proxy) can still flush.
type statusRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (s *statusRecorder) WriteHeader(status int) {
	if !s.wroteHeader {
		s.status, s.wroteHeader = status, true
	}
	s.ResponseWriter.WriteHeader(status)
}

func (s *statusRecorder) Write(b []byte) (int, error) {
	s.wroteHeader = true
	return s.ResponseWriter.Write(b)
}

func (s *statusRecorder) Unwrap() http.ResponseWriter {
	return s.ResponseWriter
}
