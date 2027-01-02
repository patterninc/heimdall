package heimdall

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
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
// exactly the ones the server routes by. `/` isn't built in: an entry there gets every request no
// other route takes.
func (h *Heimdall) validateAPI() error {
	routes := h.apiMux()
	for _, pattern := range []string{apiPrefix + `/`, `/debug/pprof/`} {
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

func (h *Heimdall) warnShadowedRoutes() {
	router, entryNames := h.extensionRouter()
	builtins := h.apiMux()
	warned := make(map[string]bool)
	for _, probe := range h.probes() {
		_, routePattern := builtins.Handler(probe)
		_, entryPattern := router.Handler(probe)
		entryName, isEntry := entryNames[entryPattern]
		key := entryPattern + ` ` + routePattern
		if routePattern == `` || !isEntry || warned[key] {
			continue
		}
		warned[key] = true
		slog.Warn(`api entry takes over a built-in route`, `api`, entryName, `path`, entryPattern, `route`, routePattern)
	}
}

func (h *Heimdall) probes() []*http.Request {
	roots := h.redirectRoots()
	var probes []*http.Request
	for _, builtin := range h.apiRoutes() {
		method, path, _ := strings.Cut(builtin.pattern, ` `)
		probes = append(probes, newProbe(method, path))
		for _, root := range roots {
			probes = append(probes, newProbe(method, root))
		}
	}
	return probes
}

func (h *Heimdall) redirectRoots() []string {
	var roots []string
	for _, entry := range h.API {
		if root, redirects := redirectRoot(entry.Path); redirects && root != `` {
			roots = append(roots, root)
		}
	}
	return roots
}

func redirectRoot(path string) (string, bool) {
	if root, exactSlash := strings.CutSuffix(path, `/{$}`); exactSlash {
		return root, true
	}
	return strings.CutSuffix(path, `/`)
}

func newProbe(method, pattern string) *http.Request {
	return &http.Request{Method: method, URL: &url.URL{Path: samplePath(pattern)}}
}

func (h *Heimdall) extensionRouter() (*http.ServeMux, map[string]string) {
	router := http.NewServeMux()
	router.Handle(apiPrefix+`/`, http.NotFoundHandler())
	entryNames := make(map[string]string, len(h.API))
	for _, entry := range h.API {
		router.Handle(entry.Path, http.NotFoundHandler())
		entryNames[entry.Path] = entry.Name
	}
	return router, entryNames
}

func samplePath(pattern string) string {
	segments := strings.Split(pattern, `/`)
	for index, segment := range segments {
		if strings.HasPrefix(segment, `{`) {
			segments[index] = `x`
		}
	}
	return strings.Join(segments, `/`)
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
			router.Handle(a.Path, h.limitRequestBody(extension(a.Name, h.Build.Version, handler)))
		}
	}
}

// extension applies the API's rules to an api plugin's handler, which it can't opt out of: an
// over-encoded path is refused (see apiHandler), an anonymous caller may only read, and every
// request is measured, tagged with its status. The request reaches the plugin with the caller
// headers set (see setCallerHeaders).
func extension(name, version string, next http.Handler) http.Handler {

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

		setCallerHeaders(r, version)
		next.ServeHTTP(recorder, r)

	})

}

// setCallerHeaders tells an api plugin, and any server it forwards the request to, who the caller
// is and which heimdall is calling: X-Heimdall-User, X-Heimdall-Groups and X-Heimdall-Version. It
// replaces whatever the client sent in them, so they can be trusted. An anonymous caller gets no
// user or groups header. Groups are sorted and comma-separated, each percent-encoded (a comma in a
// group name becomes %2C).
func setCallerHeaders(r *http.Request, version string) {

	r.Header.Del(callerUserHeader)
	r.Header.Del(callerGroupsHeader)
	r.Header.Set(versionHeader, version)

	caller := getCaller(r.Context())
	if caller.User == `` {
		return
	}
	r.Header.Set(callerUserHeader, caller.User)

	if len(caller.Groups) == 0 {
		return
	}
	groups := caller.Groups.Slice()
	slices.Sort(groups)
	for i, group := range groups {
		groups[i] = url.PathEscape(group)
	}
	r.Header.Set(callerGroupsHeader, strings.Join(groups, `,`))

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
