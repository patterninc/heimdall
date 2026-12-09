package plugin

import (
	"errors"
	"fmt"

	"github.com/patterninc/heimdall/pkg/context"
)

var ErrPluginRequired = errors.New(`plugin is required`)

// Config is the part of a config section that picks one plugin and configures it:
//
//	identity:
//	  plugin: header          # or identity.header
//	  context:
//	    user_header: X-Heimdall-User
//
// Each kind's section type, such as Identity, embeds it. Printing it redacts sensitive context values.
type Config struct {
	Plugin  string           `yaml:"plugin" json:"plugin"`
	Context *context.Context `yaml:"context,omitempty" json:"context,omitempty"`
}

// resolve finds the plugin c names, which must be of the given kind.
func (c Config) resolve(r *Registry, kind Kind) (Plugin, error) {
	if c.Plugin == `` {
		return Plugin{}, ErrPluginRequired
	}
	return r.Resolve(kind, c.Plugin)
}

// check resolves the plugin c names and checks that c's context decodes into its settings, without
// running its Init.
func (c Config) check(r *Registry, kind Kind) error {

	p, err := c.resolve(r, kind)
	if err != nil {
		return err
	}

	if err := p.decode(c.Context); err != nil {
		return fmt.Errorf("plugin %s: %w", p.ID(), err)
	}

	return nil

}

// build resolves the plugin c names and builds it, configured with c's context.
func build[T any](r *Registry, kind Kind, c Config) (T, error) {

	var zero T

	p, err := c.resolve(r, kind)
	if err != nil {
		return zero, err
	}

	v, err := p.build(c.Context)
	if err != nil {
		return zero, fmt.Errorf("plugin %s: %w", p.ID(), err)
	}

	// each kind's constructor only accepts newFuncs that return that kind's interface
	return v.(T), nil

}
