// Package heimdall runs heimdall from your own main package, with the plugins you compile in,
// including exactly one store:
//
//	func main() {
//		heimdall.Main(append(plugins.Public(), plugins.PostgresStore, echo.Plugin)...)
//	}
//
// Plugins in the config's plugin_directory (.so files) are added at startup and replace a
// compiled-in plugin with the same ID.
package heimdall

import (
	"os"

	"github.com/babourine/x/pkg/process"

	"github.com/patterninc/heimdall/internal/pkg/heimdall"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// Main runs the heimdall command line (server, validate, print, version) and exits.
func Main(plugins ...plugin.Plugin) {
	if err := heimdall.New(plugins...).Run(os.Args); err != nil {
		process.Bail(`heimdall`, err)
	}
}
