package plugin

import (
	"bytes"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/patterninc/heimdall/pkg/context"
)

// Kind is what a plugin extends. A plugin's ID is `<kind>.<name>`, for example `command.ping`.
type Kind string

const (
	KindCommand  Kind = `command`
	KindIdentity Kind = `identity`
	KindStore    Kind = `store`
	KindRBAC     Kind = `rbac`
	KindAPI      Kind = `api`
	KindSelector Kind = `selector`
)

const idSeparator = `.`

// Plugin is one registrable plugin. Make it with the constructor for its kind, such as CommandPlugin;
// the constructor's signature is what makes registration type-safe.
type Plugin struct {
	kind   Kind
	name   string
	decode func(*context.Context) error        // checks the settings: decodes them, no Init
	build  func(*context.Context) (any, error) // decodes the settings and runs Init
}

// Kind is what the plugin extends.
func (p Plugin) Kind() Kind {
	return p.kind
}

// ID is the plugin's unique name: `<kind>.<name>`.
func (p Plugin) ID() string {
	return string(p.kind) + idSeparator + p.name
}

// CommandPlugin registers a command plugin. newFunc returns a new, unconfigured instance: a pointer to
// a struct with `yaml` tags. Heimdall decodes the command's `context:` into it, calls Init() if
// the plugin has one, and uses it as the command's handler.
//
//	var Plugin = plugin.CommandPlugin(`ping`, func() *Ping { return &Ping{} })
func CommandPlugin[T Handler](name string, newFunc func() T) Plugin {
	return newPlugin(KindCommand, name, newFunc)
}

// IdentityPlugin registers an identity plugin. newFunc returns a new, unconfigured instance: a pointer
// to a struct with `yaml` tags. Heimdall decodes the `identity:` section's `context:` into it and
// calls Init() if the plugin has one.
//
//	var Plugin = plugin.IdentityPlugin(`header`, func() *Header { return &Header{} })
func IdentityPlugin[T Identifier](name string, newFunc func() T) Plugin {
	return newPlugin(KindIdentity, name, newFunc)
}

func newPlugin[T any](kind Kind, name string, newFunc func() T) Plugin {
	return Plugin{
		kind: kind,
		name: name,
		decode: func(ctx *context.Context) error {
			return decode(newFunc(), ctx)
		},
		build: func(ctx *context.Context) (any, error) {
			return configure(newFunc(), ctx)
		},
	}
}

// decode decodes ctx into v, rejecting unknown keys.
func decode(v any, ctx *context.Context) error {

	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return fmt.Errorf("plugin constructor returned %T: it must return a non-nil pointer", v)
	}

	if ctx == nil || len(*ctx) == 0 {
		return nil
	}

	// marshal the plain map: Context's own marshallers redact sensitive values
	data, err := yaml.Marshal(map[string]any(*ctx))
	if err != nil {
		return err
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(v); err != nil {
		return fmt.Errorf("context: %w", err)
	}

	return nil

}

// configure decodes ctx into v, then runs v's Init, if it has one.
func configure[T any](v T, ctx *context.Context) (T, error) {

	if err := decode(v, ctx); err != nil {
		return v, err
	}

	if i, ok := any(v).(interface{ Init() error }); ok {
		if err := i.Init(); err != nil {
			return v, err
		}
	}

	return v, nil

}

// Registry holds the plugins heimdall can use, by ID.
type Registry struct {
	plugins  map[string]Plugin
	external map[string]string // ID -> the .so file that registered it
}

// NewRegistry returns a registry of the compiled-in plugins. Two plugins with the same ID are an error.
func NewRegistry(plugins ...Plugin) (*Registry, error) {

	r := &Registry{plugins: map[string]Plugin{}, external: map[string]string{}}

	for _, p := range plugins {
		if err := validName(p); err != nil {
			return nil, err
		}
		if _, found := r.plugins[p.ID()]; found {
			return nil, fmt.Errorf("plugin %s is registered twice", p.ID())
		}
		r.plugins[p.ID()] = p
	}

	return r, nil

}

// Resolve finds a plugin by reference: a full ID (`command.ping`), or a bare name (`ping`) when
// the config entry already says which kind it is.
func (r *Registry) Resolve(kind Kind, ref string) (Plugin, error) {

	id := ref
	if refKind, _, found := strings.Cut(ref, idSeparator); !found {
		id = string(kind) + idSeparator + ref
	} else if Kind(refKind) != kind {
		return Plugin{}, fmt.Errorf("plugin %s has kind %s, want %s", ref, refKind, kind)
	}

	p, found := r.plugins[id]
	if !found {
		available := strings.Join(r.names(kind), `, `)
		if available == `` {
			available = `none`
		}
		return Plugin{}, fmt.Errorf("unknown %s plugin %q; available: %s", kind, ref, available)
	}

	return p, nil

}

// only returns the one plugin of a kind that a build registers exactly once, such as its store.
func (r *Registry) only(kind Kind) (Plugin, error) {
	names := r.names(kind)
	switch len(names) {
	case 0:
		return Plugin{}, fmt.Errorf("no %s plugin is registered", kind)
	case 1:
		return r.plugins[string(kind)+idSeparator+names[0]], nil
	default:
		return Plugin{}, fmt.Errorf("a build registers one %s plugin, found %d: %s", kind, len(names), strings.Join(names, `, `))
	}
}

// CheckCommand resolves ref to a command plugin and checks that ctx decodes into its settings,
// without building it: no Init, so no I/O.
func (r *Registry) CheckCommand(ref string, ctx *context.Context) error {
	return Config{Plugin: ref, Context: ctx}.check(r, KindCommand)
}

// NewCommand resolves ref to a command plugin and builds a handler configured with ctx.
func (r *Registry) NewCommand(ref string, ctx *context.Context) (Handler, error) {
	return build[Handler](r, KindCommand, Config{Plugin: ref, Context: ctx})
}

// names lists the bare names of the registered plugins of one kind, sorted.
func (r *Registry) names(kind Kind) []string {
	var names []string
	for _, id := range slices.Sorted(maps.Keys(r.plugins)) {
		if p := r.plugins[id]; p.kind == kind {
			names = append(names, p.name)
		}
	}
	return names
}

func validName(p Plugin) error {
	if p.name == `` || strings.Contains(p.name, idSeparator) {
		return fmt.Errorf("plugin name %q: it must be non-empty and contain no %q", p.name, idSeparator)
	}
	return nil
}
