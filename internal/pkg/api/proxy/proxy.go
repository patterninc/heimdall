// Package proxy is the api plugin that passes the requests under its path to another HTTP server,
// such as heimdall's own metrics exporter. See plugins/api/proxy/README.md.
package proxy

import (
	"errors"
	"fmt"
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

// Init checks that the target is an absolute http or https URL.
func (p *Proxy) Init() error {
	u, err := url.Parse(p.Target)
	if err != nil || (u.Scheme != `http` && u.Scheme != `https`) || u.Host == `` {
		return fmt.Errorf("%w: %q", ErrTargetInvalid, p.Target)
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
	}, nil
}
