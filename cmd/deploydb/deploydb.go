package main

import (
	"github.com/patterninc/heimdall/internal/pkg/store/postgres"
	"github.com/patterninc/heimdall/pkg/deploydb"
)

// deploydb deploys with the distributed binary's store, PostgreSQL: the same store cmd/heimdall
// compiles in.
func main() {
	deploydb.Main(postgres.Plugin)
}
