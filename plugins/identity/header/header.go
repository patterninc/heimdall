package main

import (
	"github.com/patterninc/heimdall/internal/pkg/identity/header"
	"github.com/patterninc/heimdall/pkg/plugin"
)

var Plugins = []plugin.Plugin{header.Plugin}
