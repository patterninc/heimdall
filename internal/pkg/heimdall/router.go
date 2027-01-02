package heimdall

import (
	"fmt"
	"net/http"
	"net/http/pprof"
	"os"
	"strings"
)

const (
	apiPrefix = `/api/v1`
)

type route struct {
	pattern string
	handler http.Handler
}

// router builds the HTTP handler: the auth middleware around the API, the api plugins at their
// paths and pprof (ENABLE_DEBUG=true). An api entry at `/` gets every request nothing else takes;
// the web UI is mounted that way. Without one, such a request gets 404. Metrics have their own
// port: see Metrics.
func (h *Heimdall) router() http.Handler {

	router := http.NewServeMux()
	router.Handle(apiPrefix+`/`, h.limitRequestBody(h.apiHandler()))
	if os.Getenv("ENABLE_DEBUG") == "true" {
		router.HandleFunc(`/debug/pprof/`, pprof.Index)
	}
	h.mountExtensions(router)

	return h.auth(router)

}

// apiRoutes are the API routes. Each matches one method and an exact path; {id} and {file} are
// read with r.PathValue.
func (h *Heimdall) apiRoutes() []route {
	return []route{
		// job(s) endpoints...
		{`GET ` + apiPrefix + `/job/statuses`, payloadHandler(h.getJobStatuses)},
		{`GET ` + apiPrefix + `/job/{id}/status`, payloadHandler(h.getJobStatus)},
		{`POST ` + apiPrefix + `/job/{id}/cancel`, payloadHandler(h.cancelJob)},
		{`GET ` + apiPrefix + `/job/{id}/{file}`, http.HandlerFunc(h.getJobFile)},
		{`GET ` + apiPrefix + `/job/{id}`, payloadHandler(h.getJob)},
		{`GET ` + apiPrefix + `/jobs`, payloadHandler(h.getJobs)},
		{`POST ` + apiPrefix + `/job`, payloadHandler(h.submitJob)},

		// command(s) endpoints...
		{`GET ` + apiPrefix + `/command/statuses`, payloadHandler(h.getCommandStatuses)},
		{`GET ` + apiPrefix + `/command/{id}/status`, payloadHandler(h.getCommandStatus)},
		{`PUT ` + apiPrefix + `/command/{id}/status`, payloadHandler(h.updateCommandStatus)},
		{`GET ` + apiPrefix + `/command/{id}`, payloadHandler(h.getCommand)},
		{`GET ` + apiPrefix + `/commands`, payloadHandler(h.getCommands)},

		// cluster(s) endpoints...
		{`GET ` + apiPrefix + `/cluster/statuses`, payloadHandler(h.getClusterStatuses)},
		{`GET ` + apiPrefix + `/clusters/health`, http.HandlerFunc(h.getClustersHealth)},
		{`GET ` + apiPrefix + `/cluster/{id}/health`, payloadHandler(h.getClusterHealth)},
		{`GET ` + apiPrefix + `/cluster/{id}/status`, payloadHandler(h.getClusterStatus)},
		{`PUT ` + apiPrefix + `/cluster/{id}/status`, payloadHandler(h.updateClusterStatus)},
		{`GET ` + apiPrefix + `/cluster/{id}`, payloadHandler(h.getCluster)},
		{`GET ` + apiPrefix + `/clusters`, payloadHandler(h.getClusters)},
	}
}

func (h *Heimdall) apiMux() *http.ServeMux {
	api := http.NewServeMux()
	for _, builtin := range h.apiRoutes() {
		api.Handle(builtin.pattern, builtin.handler)
	}
	return api
}

// apiHandler serves the API routes. A request no route matches gets a JSON error, never the web UI:
// 405 with an Allow header when the path exists for other methods, 404 otherwise. ServeMux decides
// which; its own replies are plain text, so only their status and Allow header are kept.
//
// A path that is percent-encoded where it needn't be (/api/v1/%63ommand/...) is refused: ServeMux
// matches the decoded path, so it would reach a handler that a proxy rule written for the plain
// path never applied to. Go sets RawPath only when the encoding differs from the default one, so
// paths that need encoding (a space in an id) still work.
func (h *Heimdall) apiHandler() http.Handler {

	api := h.apiMux()

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {

		if r.URL.RawPath != `` {
			writeAPIError(w, fmt.Errorf("%w: path is percent-encoded where it needn't be: %s", ErrBadRequest, r.URL.EscapedPath()), nil)
			return
		}

		handler, pattern := api.Handler(r)
		if pattern != `` {
			// ServeHTTP, not handler: it sets the path values
			api.ServeHTTP(w, r)
			return
		}

		reply := &statusOnly{header: http.Header{}}
		handler.ServeHTTP(reply, r)

		switch reply.status {
		case http.StatusMethodNotAllowed:
			w.Header().Set(`Allow`, reply.header.Get(`Allow`))
			writeAPIError(w, fmt.Errorf("%w: %s %s", ErrMethodNotAllowed, r.Method, r.URL.Path), nil)
		case http.StatusNotFound:
			writeAPIError(w, fmt.Errorf("%w: %s %s", ErrUnknownEndpoint, r.Method, r.URL.Path), nil)
		default:
			api.ServeHTTP(w, r)
		}

	})

}

// statusOnly records the status and headers of ServeMux's own 404 and 405 replies, and drops
// their plain-text body.
type statusOnly struct {
	header http.Header
	status int
}

func (s *statusOnly) Header() http.Header { return s.header }

func (s *statusOnly) Write(b []byte) (int, error) { return len(b), nil }

func (s *statusOnly) WriteHeader(status int) { s.status = status }

// pathValues returns the request's path wildcards by name ({id}, {file}), taken from the route
// pattern it matched, so a new route needs no list kept in sync.
func pathValues(r *http.Request) map[string]string {
	values := map[string]string{}
	for _, segment := range strings.Split(r.Pattern, `/`) {
		name, ok := strings.CutPrefix(segment, `{`)
		if !ok {
			continue
		}
		name = strings.TrimSuffix(strings.TrimSuffix(name, `}`), `...`)
		if name != `$` {
			values[name] = r.PathValue(name)
		}
	}
	return values
}
