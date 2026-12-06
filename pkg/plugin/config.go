package plugin

import (
	"github.com/patterninc/heimdall/pkg/context"
)

// Config is a config section that picks one plugin and configures it:
//
//	identity:
//	  plugin: header          # or identity.header
//	  context:
//	    header: X-Heimdall-User
//
// Printing it redacts sensitive context values.
type Config struct {
	Plugin  string           `yaml:"plugin" json:"plugin"`
	Context *context.Context `yaml:"context,omitempty" json:"context,omitempty"`
}
