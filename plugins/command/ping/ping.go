package main

import (
	"github.com/patterninc/heimdall/internal/pkg/object/command/ping"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// Plugins is what heimdall registers from this .so. ping exports the list, rather than the
// original New constructor, so e2e exercises both ways a .so can register plugins.
var Plugins = []plugin.Plugin{plugin.LegacyCommandPlugin(`ping`, ping.New)}
