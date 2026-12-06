package auth

import (
	"fmt"
	"net/http"
	"plugin"

	"gopkg.in/yaml.v3"

	heimdallContext "github.com/patterninc/heimdall/pkg/context"
	hp "github.com/patterninc/heimdall/pkg/plugin"
)

const (
	pluginKey         = `plugin`
	contextKey        = `context`
	newPluginFunction = `New`
)

var (
	ErrNoPluginKey       = fmt.Errorf(`no 'plugin' key in auth`)
	ErrPluginKeyNoString = fmt.Errorf(`'plugin' key in auth is not a string`)
	ErrContextNotMap     = fmt.Errorf(`'context' in auth is not a map`)
	ErrNoAuthPlugin      = fmt.Errorf(`unexpected plugin in auth`)
)

// Auth is the configured auth plugin. Decoding the config only records which plugin to use and
// its context; Build loads it, so `heimdall validate` and `heimdall print` don't.
type Auth struct {
	Plugin  hp.Auth // set by Build
	ref     string
	context map[string]any
}

type hasInit interface {
	Init() error
}

func (a *Auth) UnmarshalYAML(unmarshal func(interface{}) error) error {

	value := make(map[string]any)

	if err := unmarshal(&value); err != nil {
		return err
	}

	pluginNameValue, found := value[pluginKey]
	if !found {
		return ErrNoPluginKey
	}

	pluginName, ok := pluginNameValue.(string)
	if !ok {
		return ErrPluginKeyNoString
	}

	var context map[string]any
	if raw, found := value[contextKey]; found && raw != nil {
		if context, ok = raw.(map[string]any); !ok {
			return ErrContextNotMap
		}
	}

	*a = Auth{ref: pluginName, context: context}

	return nil

}

// MarshalYAML prints the auth config as it was written, with sensitive context values redacted.
func (a *Auth) MarshalYAML() (any, error) {
	out := struct {
		Plugin  string                   `yaml:"plugin"`
		Context *heimdallContext.Context `yaml:"context,omitempty"`
	}{Plugin: a.ref}
	if a.context != nil {
		c := heimdallContext.Context(a.context)
		out.Context = &c
	}
	return out, nil
}

// Resolve checks that the plugin exists and exports the auth constructor, without calling it.
func (a *Auth) Resolve() error {
	_, err := a.newFunc()
	return err
}

// Build loads the plugin, applies its context and runs its Init, if it has one.
func (a *Auth) Build() error {

	newPluginFunc, err := a.newFunc()
	if err != nil {
		return err
	}

	authPlugin, err := newPluginFunc()
	if err != nil {
		return err
	}

	// let's unmarshal context to the plugin object
	if a.context != nil {
		yamlContext, err := yaml.Marshal(a.context)
		if err != nil {
			return err
		}
		if err := yaml.Unmarshal(yamlContext, authPlugin); err != nil {
			return err
		}
	}

	// do we have Init function?
	if init, ok := authPlugin.(hasInit); ok {
		if err := init.Init(); err != nil {
			return err
		}
	}

	a.Plugin = authPlugin

	return nil

}

func (a *Auth) newFunc() (func() (hp.Auth, error), error) {

	p, err := plugin.Open(a.ref)
	if err != nil {
		return nil, err
	}

	newFunc, err := p.Lookup(newPluginFunction)
	if err != nil {
		return nil, err
	}

	// is it our plugin?
	newPluginFunc, ok := newFunc.(func() (hp.Auth, error))
	if !ok {
		return nil, ErrNoAuthPlugin
	}

	return newPluginFunc, nil

}

func (a *Auth) GetUser(r *http.Request) (string, error) {
	return a.Plugin.GetUser(r)
}
