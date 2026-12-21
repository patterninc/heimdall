// Package plugins lists the plugins that ship with heimdall, for builds that compile them in. A
// build compiles in exactly one store, such as PostgresStore:
//
//	heimdall.Main(append(plugins.Public(), plugins.PostgresStore)...)
//
// plugins/<kind>/<name>/ builds the same plugins as .so files for plugin_directory, as <kind>/<name>.so.
package plugins

import (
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
