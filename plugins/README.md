# Plugins

A plugin extends heimdall. Today that means command plugins: the code that runs a job.

Every plugin has an ID, `<kind>.<name>`, such as `command.ping`. In config, a command names
its plugin by the bare name (`plugin: ping`) or by the full ID (`plugin: command.ping`).

## Writing a command plugin

A plugin is an ordinary Go package: a struct, its methods, and one line that registers it.

```go
package echo

type Echo struct {
	Greeting string `yaml:"greeting"` // set from the command's `context:` in config
}

// Init is optional. It runs after the context is applied: validate and set defaults here.
func (e *Echo) Init() error {
	if e.Greeting == `` {
		return errors.New(`greeting is required`)
	}
	return nil
}

// Execute runs one job.
func (e *Echo) Execute(ctx context.Context, r *plugin.Runtime, j *job.Job, c *cluster.Cluster) error {
	j.Result, _ = result.FromMessage(e.Greeting)
	return nil
}

// Cleanup stops any remote work one job started. It's called for jobs the janitor gives up on.
func (e *Echo) Cleanup(ctx context.Context, jobID string, c *cluster.Cluster) error {
	return nil
}

var Plugin = plugin.Command(`echo`, func() *Echo { return &Echo{Greeting: `hello`} })
```

Heimdall does the rest: for each command that uses the plugin, it calls the constructor,
decodes the command's `context:` into the struct (an unknown key is an error), calls `Init` if
there is one, and uses the result as that command's handler.

Optional behaviour is a method: implement `plugin.HealthChecker`, `plugin.ResultStreamer` or
`plugin.Resumer` and heimdall uses it.

## Shipping a plugin

**Compiled in.** Write your own `main` and list the plugins you want:

```go
package main

import (
	"github.com/patterninc/heimdall/pkg/heimdall"
	"github.com/patterninc/heimdall/plugins"

	"example.com/you/echo"
)

func main() {
	heimdall.Main(append(plugins.Public(), echo.Plugin)...)
}
```

`plugins.Public()` is every plugin that ships with heimdall.

**As a `.so` file** in `plugin_directory`, or any directory under it (heimdall loads them all;
the plugin itself says what kind it is). Build a `main` package that exports the same list:

```go
package main

import (
	"github.com/patterninc/heimdall/pkg/plugin"

	"example.com/you/echo"
)

var Plugins = []plugin.Plugin{echo.Plugin}
```

`go build -buildmode=plugin` it with exactly the toolchain and flags heimdall was built with.
A `.so` plugin replaces a compiled-in plugin with the same ID (heimdall logs it).

The plugins that ship with heimdall live in `plugins/<kind>/<name>/` and build as `<kind>/<name>.so`.
Most command plugins still export the original constructor,
`func New(*context.Context) (plugin.Handler, error)`; a `.so` that exports `New` instead of
`Plugins` registers as `command.<file name>`, and `plugin.LegacyCommand` registers that
constructor when compiled in.
