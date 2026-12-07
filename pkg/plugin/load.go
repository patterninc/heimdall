package plugin

import (
	"fmt"
	"io/fs"
	"log"
	"path/filepath"
	goplugin "plugin"
	"strings"
)

const (
	soExtension = `.so`

	// pluginsSymbol is what a .so exports to register its plugins: var Plugins = []plugin.Plugin{...}
	pluginsSymbol = `Plugins`
)

// symbols is what registering needs from an opened .so: *plugin.Plugin has it, and so can a test fake.
type symbols interface {
	Lookup(string) (goplugin.Symbol, error)
}

// LoadDir registers the plugins in every .so file in dir and its subdirectories. Subdirectories
// only organize files (heimdall builds plugins/<kind>/<name>/ as <kind>/<name>.so): a plugin's
// kind comes from the plugin itself. A .so plugin replaces a compiled-in plugin with the same ID;
// two .so files registering the same ID are an error.
func (r *Registry) LoadDir(dir string) error {

	return filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), soExtension) {
			return nil
		}
		name, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if err := r.loadFile(path, name); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		return nil
	})

}

// loadFile registers the plugins in the .so at path; name is its path relative to plugin_directory.
func (r *Registry) loadFile(path, name string) error {

	so, err := goplugin.Open(path)
	if err != nil {
		return err
	}

	return r.addFrom(so, name)

}

// addFrom registers the plugins listed in so's Plugins symbol; name is the .so's path relative to
// plugin_directory.
func (r *Registry) addFrom(so symbols, name string) error {

	symbol, err := so.Lookup(pluginsSymbol)
	if err != nil {
		return fmt.Errorf("exports no %s: a .so registers its plugins with `var %s = []plugin.Plugin{...}`", pluginsSymbol, pluginsSymbol)
	}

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
