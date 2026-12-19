package plugin

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	heimdallContext "github.com/patterninc/heimdall/pkg/context"
)

var (
	ErrAPINameRequired = errors.New(`api name is required`)
	ErrAPIPathInvalid  = errors.New(`api path must start with /`)
)

// Extension adds an HTTP handler to heimdall's server. It's what an api plugin implements: heimdall
// mounts the handler at the path its `api:` entry names.
//
// Heimdall applies its own rules before the handler sees a request: the identity plugin identifies
// the caller (rejected credentials get 401), anonymous callers may only GET and HEAD, the request
// body is limited, and every request is measured. The request carries the caller as headers, set by
// heimdall and never by the client, for a plugin that forwards it: X-Heimdall-User,
// X-Heimdall-Groups (sorted, comma-separated, each group percent-encoded) and X-Heimdall-Version.
// An anonymous caller has no user or groups. The handler decides everything else, including which
// methods it serves and who may use them (Host.IsAdmin).
type Extension interface {
	// Handler returns the handler to mount. Heimdall calls it once, after building the store, so an
	// error here stops startup.
	Handler(host Host) (http.Handler, error)
}

// Host is what heimdall gives an api plugin.
type Host struct {
	// Store is heimdall's store: commands, clusters and jobs, and for a SQL store its database
	// (Store.DB). It runs in heimdall's process, with heimdall's access.
	Store *Store
	// Caller returns who made the request; anonymous is the zero Caller.
	Caller func(r *http.Request) Caller
	// IsAdmin reports whether the caller is one of the `admins:`.
	IsAdmin func(c Caller) bool
}

// APIPlugin registers an api plugin. newFunc returns a new, unconfigured instance: a pointer to a
// struct with `yaml` tags. Heimdall decodes the entry's `context:` into it, calls Init() if the
// plugin has one, then mounts the handler its Handler returns.
//
//	var Plugin = plugin.APIPlugin(`proxy`, func() *Proxy { return &Proxy{} })
func APIPlugin[T Extension](name string, newFunc func() T) Plugin {
	return newPlugin(KindAPI, name, newFunc)
}

// API is one entry of the `api:` config list: an api plugin and where heimdall mounts it. A path
// that ends in / mounts the plugin on that whole subtree. A plugin at path / gets every request no
// other route takes; the web UI is served that way.
//
//	api:
//	  - name: metrics
//	    path: /metrics
//	    plugin: proxy           # or api.proxy
//	    context:
//	      target: http://localhost:9091
type API struct {
	Name      string `yaml:"name" json:"name"`
	Path      string `yaml:"path" json:"path"`
	Config    `yaml:",inline"`
	Extension `yaml:"-" json:"-"` // set by Build
}

// printedAPI is an entry as print shows it: its config, with passwords in URLs hidden.
type printedAPI struct {
	Name    string                   `yaml:"name" json:"name"`
	Path    string                   `yaml:"path" json:"path"`
	Plugin  string                   `yaml:"plugin" json:"plugin"`
	Context *heimdallContext.Context `yaml:"context,omitempty" json:"context,omitempty"`
}

func (a API) printed() printedAPI {
	return printedAPI{Name: a.Name, Path: a.Path, Plugin: a.Plugin, Context: redactContext(a.Context)}
}

// MarshalYAML prints the entry's config with secrets redacted: sensitive keys, and the password
// inside any URL among its settings (a proxy's target, say), as the store section does.
func (a API) MarshalYAML() (any, error) {
	return a.printed(), nil
}

// MarshalJSON prints the entry the same way.
func (a API) MarshalJSON() ([]byte, error) {
	return json.Marshal(a.printed())
}

// Check checks the entry's own fields: a name, and a path that starts with /.
func (a *API) Check() error {
	if a.Name == `` {
		return ErrAPINameRequired
	}
	if !strings.HasPrefix(a.Path, `/`) {
		return fmt.Errorf("%w: %q", ErrAPIPathInvalid, a.Path)
	}
	return nil
}

// Resolve checks the entry, that the plugin it names exists and is an api plugin, and that its
// context decodes into the plugin's settings, without building it: no Init, so no I/O.
func (a *API) Resolve(r *Registry) error {
	if err := a.Check(); err != nil {
		return err
	}
	return a.check(r, KindAPI)
}

// Build builds the plugin the entry names, configured with its context.
func (a *API) Build(r *Registry) (err error) {
	if err := a.Check(); err != nil {
		return err
	}
	a.Extension, err = build[Extension](r, KindAPI, a.Config)
	return err
}
