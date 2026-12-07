package main

import (
	"github.com/patterninc/heimdall/internal/pkg/object/command/shell"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// Plugins is what heimdall registers from this .so.
var Plugins = []plugin.Plugin{shell.Plugin}
