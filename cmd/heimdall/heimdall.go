package main

import (
	"github.com/patterninc/heimdall/internal/pkg/store/postgres"
	"github.com/patterninc/heimdall/pkg/heimdall"
)

// The distributed binary compiles in only its store, PostgreSQL: command and identity plugins come
// from plugin_directory, as before.
func main() {
	heimdall.Main(postgres.Plugin)
}
