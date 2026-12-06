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
)

const idSeparator = `.`

// Plugin is one registrable plugin. Make it with the constructor for its kind, such as Command;
// the constructor's signature is what makes registration type-safe.
type Plugin struct {
	kind  Kind
	name  string
	build func(*context.Context) (any, error)
}

// ID is the plugin's unique name: `<kind>.<name>`.
func (p Plugin) ID() string {
	return string(p.kind) + idSeparator + p.name
}

// Command registers a command plugin. newFunc returns a new, unconfigured instance: a pointer to
// a struct with `yaml` tags. Heimdall decodes the command's `context:` into it, calls Init() if
// the plugin has one, and uses it as the command's handler.
//
//	var Plugin = plugin.Command(`ping`, func() *Ping { return &Ping{} })
func Command[T Handler](name string, newFunc func() T) Plugin {
	return Plugin{kind: KindCommand, name: name, build: func(ctx *context.Context) (any, error) {
		return configure(newFunc(), ctx)
	}}
}

// LegacyCommand registers a command plugin written against the original constructor, which decodes
// its own context: `func New(*context.Context) (plugin.Handler, error)`. New plugins use Command.
func LegacyCommand(name string, newFunc func(*context.Context) (Handler, error)) Plugin {
	return Plugin{kind: KindCommand, name: name, build: func(ctx *context.Context) (any, error) {
		return newFunc(ctx)
	}}
}

// Identity registers an identity plugin. newFunc returns a new, unconfigured instance: a pointer
// to a struct with `yaml` tags. Heimdall decodes the `identity:` section's `context:` into it and
// calls Init() if the plugin has one.
//
//	var Plugin = plugin.Identity(`header`, func() *Header { return &Header{} })
func Identity[T Identifier](name string, newFunc func() T) Plugin {
	return Plugin{kind: KindIdentity, name: name, build: func(ctx *context.Context) (any, error) {
		return configure(newFunc(), ctx)
	}}
}

// configure decodes ctx into v, rejecting unknown keys, then runs v's Init, if it has one.
func configure[T any](v T, ctx *context.Context) (T, error) {

	if reflect.ValueOf(v).Kind() != reflect.Pointer {
		return v, fmt.Errorf("plugin constructor returned %T: it must return a pointer", v)
	}

	if ctx != nil && len(*ctx) > 0 {
		// marshal the plain map: Context's own marshallers redact sensitive values
		data, err := yaml.Marshal(map[string]any(*ctx))
		if err != nil {
			return v, err
		}
		decoder := yaml.NewDecoder(bytes.NewReader(data))
		decoder.KnownFields(true)
		if err := decoder.Decode(v); err != nil {
			return v, fmt.Errorf("context: %w", err)
		}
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

// NewCommand resolves ref to a command plugin and builds a handler configured with ctx.
func (r *Registry) NewCommand(ref string, ctx *context.Context) (Handler, error) {

	p, err := r.Resolve(KindCommand, ref)
	if err != nil {
		return nil, err
	}

	h, err := p.build(ctx)
	if err != nil {
		return nil, fmt.Errorf("plugin %s: %w", p.ID(), err)
	}

	// Command and LegacyCommand only accept constructors that return a Handler
	return h.(Handler), nil

}

// NewIdentity resolves ref to an identity plugin and builds it, configured with ctx.
func (r *Registry) NewIdentity(ref string, ctx *context.Context) (Identifier, error) {

	p, err := r.Resolve(KindIdentity, ref)
	if err != nil {
		return nil, err
	}

	i, err := p.build(ctx)
	if err != nil {
		return nil, fmt.Errorf("plugin %s: %w", p.ID(), err)
	}

	// Identity only accepts constructors that return an Identifier
	return i.(Identifier), nil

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
