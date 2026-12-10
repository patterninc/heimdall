package main

import (
	"github.com/patterninc/heimdall/internal/pkg/api/health"
	"github.com/patterninc/heimdall/internal/pkg/api/proxy"
	"github.com/patterninc/heimdall/internal/pkg/store/postgres"
	"github.com/patterninc/heimdall/pkg/heimdall"
)

// The distributed binary compiles in its store, PostgreSQL, and the api plugins that ship with
// heimdall (health, proxy): command and identity plugins come from plugin_directory, as before.
func main() {
	heimdall.Main(postgres.Plugin, health.Plugin, proxy.Plugin)
}
