// Package proxy is the api plugin that passes the requests under its path to another HTTP server,
// such as heimdall's own metrics exporter. See plugins/api/proxy/README.md.
package proxy

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"

	"github.com/patterninc/heimdall/pkg/plugin"
)

var ErrTargetInvalid = errors.New(`proxy: target must be an absolute http or https URL`)

// Plugin registers this plugin as api.proxy.
var Plugin = plugin.APIPlugin(`proxy`, New)

// Proxy passes requests to Target, keeping their path and query.
type Proxy struct {
	Target string `yaml:"target"`

	target *url.URL
}

func New() *Proxy {
	return &Proxy{}
}

// Init checks that the target is an absolute http or https URL. The error never repeats a password
// the target holds.
func (p *Proxy) Init() error {
	u, err := url.Parse(p.Target)
	if err != nil {
		return ErrTargetInvalid
	}
	if (u.Scheme != `http` && u.Scheme != `https`) || u.Host == `` {
		return fmt.Errorf("%w: %q", ErrTargetInvalid, u.Redacted())
	}
	p.target = u
	return nil
}

// Handler returns a reverse proxy to the target. It sets X-Forwarded-For, -Host and -Proto, and
// otherwise passes the request as the client sent it.
func (p *Proxy) Handler(plugin.Host) (http.Handler, error) {
	return &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(p.target)
			r.SetXForwarded()
		},
		ErrorHandler: proxyError,
	}, nil
}

// proxyError answers a request the proxy couldn't complete. A body over heimdall's limit is the
// client's mistake, 413 as on every other route; anything else is the target's, 502.
func proxyError(w http.ResponseWriter, r *http.Request, err error) {
	if tooLarge := (*http.MaxBytesError)(nil); errors.As(err, &tooLarge) {
		http.Error(w, http.StatusText(http.StatusRequestEntityTooLarge), http.StatusRequestEntityTooLarge)
		return
	}
	slog.Warn("proxy: target failed", "path", r.URL.Path, "error", err)
	http.Error(w, http.StatusText(http.StatusBadGateway), http.StatusBadGateway)
}
