package main

import (
	"github.com/patterninc/heimdall/internal/pkg/rbac/ranger"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// Plugins is what heimdall registers from this .so.
var Plugins = []plugin.Plugin{ranger.Plugin}
