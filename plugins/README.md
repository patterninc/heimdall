# Plugins

A plugin extends heimdall. There are four kinds:

| Kind | What it does | Configured in | Ships with heimdall |
|---|---|---|---|
| `command` | runs a job | each command's `plugin:` | `plugins/command/*` |
| `identity` | tells heimdall who made a request | the `identity:` section | [`header`](identity/header/README.md): ⚠️ only safe behind a secure reverse proxy |
| `store` | keeps commands, clusters and jobs | the `store:` section | `postgres`, compiled in |
| `rbac` | decides whether a user's query may touch the data it reads and writes | each entry of `rbac:`, used by clusters by name | [`ranger`](rbac/ranger/README.md) |

Every plugin has an ID, `<kind>.<name>`, such as `command.ping`. Config names a plugin by its bare
name (`plugin: ping`), since the section says which kind it is, or by its full ID
(`plugin: command.ping`).

An identity plugin is written the same way as the command plugin below: implement
`plugin.Identifier` (`GetUser`) and register it with `plugin.IdentityPlugin`.

An rbac plugin checks the queries that commands such as `trino` run, not calls to heimdall's API.
Implement `plugin.AccessChecker` (`HasAccess`) and register it with `plugin.RBACPlugin`. Each
`rbac:` entry has a `name`, and the clusters that list that name run their queries past it. Each
cluster chooses, per rbac, what a denial does with `on_deny`: `warn` (the default) runs the query and
writes a warning to the job's stderr; `block` fails the job before the query is sent. A check that
fails, such as a query the rbac can't parse, is treated the same way as a denial.

```yaml
rbac:
  - name: lake
    plugin: ranger            # or rbac.ranger
    context: { ... }          # the plugin's settings
clusters:
  - name: trino-prod
    rbac:
      - name: lake
        on_deny: block        # optional: warn (the default) or block
```

A command plugin that runs queries checks them with `c.CheckQuery(ctx, user, query)` on the job's
cluster; today that's `trino`.

A build has exactly one store, so the `store:` section holds the store's settings directly, with
no `plugin:` key:

```yaml
store:
  connection_string: postgres://heimdall@db:5432/heimdall?sslmode=disable
```

Each build compiles in exactly one store plugin and passes it to `heimdall.Main`: the distributed
binary passes `store.postgres` (`plugins.PostgresStore`). A build without one, or with two, fails
startup. A store isn't loaded from a `.so`. To write one, implement `plugin.Storer` and register it
with `plugin.StorePlugin`; the contract, and what each method must guarantee, is in
`pkg/plugin/store.go`. Run the conformance suite, `test/pkg/storetest`, from your store's tests:
it checks those guarantees through the interface (see `internal/pkg/store/postgres/conformance_test.go`).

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

var Plugin = plugin.CommandPlugin(`echo`, func() *Echo { return &Echo{Greeting: `hello`} })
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
	heimdall.Main(append(plugins.Public(), plugins.PostgresStore, echo.Plugin)...)
}
```

`plugins.Public()` is every command and identity plugin that ships with heimdall. The store is
separate, because a build picks exactly one: `plugins.PostgresStore`, or your own.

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

The plugins that ship with heimdall live in `plugins/<kind>/<name>/` and build as `<kind>/<name>.so`,
each exporting `Plugins` as above. A `.so` that doesn't export `Plugins` fails startup.
