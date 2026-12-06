package main

import (
	"github.com/patterninc/heimdall/pkg/heimdall"
)

// The distributed binary compiles no plugins in: they come from plugin_directory, as before.
func main() {
	heimdall.Main()
}
