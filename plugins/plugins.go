// Package plugins lists the plugins that ship with heimdall, for builds that compile them in:
//
//	heimdall.Main(plugins.Public()...)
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
	"github.com/patterninc/heimdall/pkg/plugin"
)

// Public returns the plugins that ship with heimdall.
func Public() []plugin.Plugin {
	return []plugin.Plugin{
		plugin.LegacyCommandPlugin(`clickhouse`, clickhouse.New),
		plugin.LegacyCommandPlugin(`dynamo`, dynamo.New),
		plugin.LegacyCommandPlugin(`ecs`, ecs.New),
		plugin.LegacyCommandPlugin(`glue`, glue.New),
		plugin.LegacyCommandPlugin(`ping`, ping.New),
		plugin.LegacyCommandPlugin(`postgres`, postgres.New),
		plugin.LegacyCommandPlugin(`shell`, shell.New),
		plugin.LegacyCommandPlugin(`snowflake`, snowflake.New),
		plugin.LegacyCommandPlugin(`spark`, spark.New),
		plugin.LegacyCommandPlugin(`sparkeks`, sparkeks.New),
		plugin.LegacyCommandPlugin(`starrocks`, starrocks.New),
		plugin.LegacyCommandPlugin(`trino`, trino.New),
		header.Plugin,
	}
}
