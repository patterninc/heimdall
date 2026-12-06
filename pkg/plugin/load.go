package plugin

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	goplugin "plugin"
	"strings"

	"github.com/patterninc/heimdall/pkg/context"
)

const (
	soExtension = `.so`

	// pluginsSymbol is what a .so exports to register any plugins: var Plugins = []plugin.Plugin{...}
	pluginsSymbol = `Plugins`

	// legacySymbol is the original command plugin constructor, registered under the file's name
	legacySymbol = `New`
)

// LoadDir registers the plugins in every .so file in dir. A .so plugin replaces a compiled-in
// plugin with the same ID; two .so files registering the same ID are an error.
func (r *Registry) LoadDir(dir string) error {

	files, err := os.ReadDir(dir)
	if err != nil {
		return err
	}

	for _, file := range files {
		if file.IsDir() || !strings.HasSuffix(file.Name(), soExtension) {
			continue
		}
		if err := r.loadFile(dir, file.Name()); err != nil {
			return fmt.Errorf("%s: %w", file.Name(), err)
		}
	}

	return nil

}

func (r *Registry) loadFile(dir, name string) error {

	so, err := goplugin.Open(filepath.Join(dir, name))
	if err != nil {
		return err
	}

	if symbol, err := so.Lookup(pluginsSymbol); err == nil {
		plugins, ok := symbol.(*[]Plugin)
		if !ok {
			return fmt.Errorf("%s is a %T, want []plugin.Plugin", pluginsSymbol, symbol)
		}
		for _, p := range *plugins {
			if err := r.addExternal(p, name); err != nil {
				return err
			}
		}
		return nil
	}

	symbol, err := so.Lookup(legacySymbol)
	if err != nil {
		return fmt.Errorf("exports neither %s nor %s", pluginsSymbol, legacySymbol)
	}

	// a New of another type is a legacy auth plugin, which the config names by path: not ours to register
	if newFunc, ok := symbol.(func(*context.Context) (Handler, error)); ok {
		return r.addExternal(LegacyCommand(strings.TrimSuffix(name, soExtension), newFunc), name)
	}

	return nil

}

func (r *Registry) addExternal(p Plugin, file string) error {

	if err := validName(p); err != nil {
		return err
	}

	id := p.ID()
	if earlier, found := r.external[id]; found {
		return fmt.Errorf("plugin %s is also in %s", id, earlier)
	}
	if _, found := r.plugins[id]; found {
		log.Printf("plugin %s: %s replaces the compiled-in plugin", id, file)
	}

	r.plugins[id] = p
	r.external[id] = file

	return nil

}
