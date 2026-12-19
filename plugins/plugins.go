// Package plugins lists the plugins that ship with heimdall, for builds that compile them in. A
// build compiles in exactly one store, such as PostgresStore, and the API plugins:
//
//	heimdall.Main(append(append(plugins.Public(), plugins.API()...), plugins.PostgresStore)...)
//
// plugins/<kind>/<name>/ builds the Public plugins as .so files for plugin_directory, as
// <kind>/<name>.so. The store and the API plugins have no .so: the distributed binary compiles them in.
package plugins

import (
	"github.com/patterninc/heimdall/internal/pkg/api/health"
	"github.com/patterninc/heimdall/internal/pkg/api/proxy"
	"github.com/patterninc/heimdall/internal/pkg/identity/header"
	"github.com/patterninc/heimdall/internal/pkg/object/command/clickhouse"
	"github.com/patterninc/heimdall/internal/pkg/object/command/dynamo"
	"github.com/patterninc/heimdall/internal/pkg/object/command/ecs"
	"github.com/patterninc/heimdall/internal/pkg/object/command/glue"
	"github.com/patterninc/heimdall/internal/pkg/object/command/ping"
	"github.com/patterninc/heimdall/internal/pkg/object/command/postgres"
	"github.com/patterninc/heimdall/internal/pkg/object/command/shell"
	"github.com/patterninc/heimdall/internal/pkg/object/command/snowflake"
	"github.com/patterninc/heimdall/internal/pkg/object/command/spark"
	"github.com/patterninc/heimdall/internal/pkg/object/command/sparkeks"
	"github.com/patterninc/heimdall/internal/pkg/object/command/starrocks"
	"github.com/patterninc/heimdall/internal/pkg/object/command/trino"
	"github.com/patterninc/heimdall/internal/pkg/rbac/ranger"
	postgresStore "github.com/patterninc/heimdall/internal/pkg/store/postgres"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// PostgresStore is the store.postgres plugin: heimdall's store on PostgreSQL. It isn't in Public,
// because a build has exactly one store and picks it.
var PostgresStore = postgresStore.Plugin

// API returns the api plugins that ship with heimdall: health and proxy. The distributed binary
// compiles them in, so they aren't in Public, which lists the plugins built as .so files.
func API() []plugin.Plugin {
	return []plugin.Plugin{health.Plugin, proxy.Plugin}
}

// Public returns the command, identity and rbac plugins that ship with heimdall.
func Public() []plugin.Plugin {
	return []plugin.Plugin{
		clickhouse.Plugin,
		dynamo.Plugin,
		ecs.Plugin,
		glue.Plugin,
		ping.Plugin,
		postgres.Plugin,
		shell.Plugin,
		snowflake.Plugin,
		spark.Plugin,
		sparkeks.Plugin,
		starrocks.Plugin,
		trino.Plugin,
		header.Plugin,
		ranger.Plugin,
	}
}
