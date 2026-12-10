// Package deploydb deploys a database schema from a list file, through the build's store plugin:
//
//	func main() {
//		deploydb.Main(plugins.PostgresStore)
//	}
//
// It reads the `store:` section of a heimdall config, configures the store plugin with it as
// heimdall does, and has the store run the scripts the list file names. The store must implement
// plugin.Deployer. Pass the same store plugin to heimdall.Main and deploydb.Main.
package deploydb

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/babourine/x/pkg/config"
	"github.com/babourine/x/pkg/process"

	"github.com/patterninc/heimdall/pkg/plugin"
)

const usage = `deploydb [-conf <config file>] <list file>`

var errStoreRequired = errors.New(`store: is required`)

// Main runs deploydb with the build's store plugin and exits on failure.
func Main(store plugin.Plugin) {
	if err := run(context.Background(), os.Args[1:], store); err != nil {
		process.Bail(`deploydb`, err)
	}
}

// run parses args (without the program name), reads the config's store section and deploys the
// list file with store.
func run(ctx context.Context, args []string, store plugin.Plugin) error {

	fs := flag.NewFlagSet(`deploydb`, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	configFile := fs.String(`conf`, `/etc/heimdall/heimdall.yaml`, `config file`)
	if err := fs.Parse(args); err != nil || fs.NArg() != 1 {
		return fmt.Errorf("usage: %s", usage)
	}

	// the config is heimdall's: deploydb reads only its store section
	var conf struct {
		Store *plugin.Store `yaml:"store"`
	}
	if err := config.LoadYAML(*configFile, &conf); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	if conf.Store == nil {
		return errStoreRequired
	}

	registry, err := plugin.NewRegistry(store)
	if err != nil {
		return err
	}
	if err := conf.Store.Build(registry); err != nil {
		return fmt.Errorf("store: %w", err)
	}

	return conf.Store.Deploy(ctx, fs.Arg(0))

}
