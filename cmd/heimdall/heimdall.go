package main

import (
	"os"

	"github.com/babourine/x/pkg/process"

	"github.com/patterninc/heimdall/internal/pkg/heimdall"
)

func main() {

	h := heimdall.New()

	if err := h.Run(os.Args); err != nil {
		process.Bail(`heimdall`, err)
	}

}
