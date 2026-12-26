package heimdall

import (
	"fmt"
	"net/http"
	"net/http/httputil"
	"net/http/pprof"
	"net/url"
	"os"
	"strings"
)

const (
	apiPrefix = `/api/v1`
)

// router builds the HTTP handler: the auth middleware around the API, the api plugins at their
// paths, pprof (ENABLE_DEBUG=true) and the web UI proxy for everything else. Metrics have their own
// port: see Metrics.
func (h *Heimdall) router() http.Handler {

	router := http.NewServeMux()
	router.Handle(apiPrefix+`/`, h.limitRequestBody(h.apiHandler()))
	if os.Getenv("ENABLE_DEBUG") == "true" {
		router.HandleFunc(`/debug/pprof/`, pprof.Index)
	}
	router.Handle(`/`, http.StripPrefix(`/`, http.HandlerFunc(h.webUI)))

	h.mountExtensions(router)

	return h.auth(router)

}

// apiMux holds the API routes. Each matches one method and an exact path; {id} and {file} are
// read with r.PathValue.
func (h *Heimdall) apiMux() *http.ServeMux {

	api := http.NewServeMux()

	// job(s) endpoints...
	api.HandleFunc(`GET `+apiPrefix+`/job/statuses`, payloadHandler(h.getJobStatuses))
	api.HandleFunc(`GET `+apiPrefix+`/job/{id}/status`, payloadHandler(h.getJobStatus))
	api.HandleFunc(`POST `+apiPrefix+`/job/{id}/cancel`, payloadHandler(h.cancelJob))
	api.HandleFunc(`GET `+apiPrefix+`/job/{id}/{file}`, h.getJobFile)
	api.HandleFunc(`GET `+apiPrefix+`/job/{id}`, payloadHandler(h.getJob))
	api.HandleFunc(`GET `+apiPrefix+`/jobs`, payloadHandler(h.getJobs))
	api.HandleFunc(`POST `+apiPrefix+`/job`, payloadHandler(h.submitJob))

	// command(s) endpoints...
	api.HandleFunc(`GET `+apiPrefix+`/command/statuses`, payloadHandler(h.getCommandStatuses))
	api.HandleFunc(`GET `+apiPrefix+`/command/{id}/status`, payloadHandler(h.getCommandStatus))
	api.HandleFunc(`PUT `+apiPrefix+`/command/{id}/status`, payloadHandler(h.updateCommandStatus))
	api.HandleFunc(`GET `+apiPrefix+`/command/{id}`, payloadHandler(h.getCommand))
	api.HandleFunc(`GET `+apiPrefix+`/commands`, payloadHandler(h.getCommands))

	// cluster(s) endpoints...
	api.HandleFunc(`GET `+apiPrefix+`/cluster/statuses`, payloadHandler(h.getClusterStatuses))
	api.HandleFunc(`GET `+apiPrefix+`/clusters/health`, h.getClustersHealth)
	api.HandleFunc(`GET `+apiPrefix+`/cluster/{id}/health`, payloadHandler(h.getClusterHealth))
	api.HandleFunc(`GET `+apiPrefix+`/cluster/{id}/status`, payloadHandler(h.getClusterStatus))
	api.HandleFunc(`PUT `+apiPrefix+`/cluster/{id}/status`, payloadHandler(h.updateClusterStatus))
	api.HandleFunc(`GET `+apiPrefix+`/cluster/{id}`, payloadHandler(h.getCluster))
	api.HandleFunc(`GET `+apiPrefix+`/clusters`, payloadHandler(h.getClusters))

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

// webUI passes the request to the Next.js web UI, with the caller's user name and heimdall's
// version.
func (h *Heimdall) webUI(w http.ResponseWriter, r *http.Request) {

	proxy := httputil.NewSingleHostReverseProxy(&url.URL{
		Scheme: webUIProxyScheme,
		Host:   webUIProxyHost,
	})

	// pass the username to web UI
	username := defaultUsername
	if u := getUsername(r); u != `` {
		username = u
	}

	r.Header.Set(webUIUsernameHeader, username)
	r.Header.Set(webUIVersionHeader, h.Build.Version)

	proxy.ServeHTTP(w, r)

}
