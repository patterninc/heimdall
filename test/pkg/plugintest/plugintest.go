// Package plugintest builds plugins in tests the way heimdall builds them at startup.
package plugintest

import (
	"reflect"
	"strings"
	"testing"

	heimdallContext "github.com/patterninc/heimdall/pkg/context"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// BuildCommand builds the command plugin p configured with context, as heimdall does for a command's
// `context:`. A nil context is a command without one.
func BuildCommand(t *testing.T, p plugin.Plugin, context map[string]any) (plugin.Handler, error) {

	t.Helper()

	r, err := plugin.NewRegistry(p)
	if err != nil {
		t.Fatal(err)
	}

	var ctx *heimdallContext.Context
	if context != nil {
		c := heimdallContext.Context(context)
		ctx = &c
	}

	return r.NewCommand(p.ID(), ctx)

}

// Case is one command context to build a plugin from, and what it should build: Want when WantErr
// is empty, otherwise an error containing WantErr.
type Case[T plugin.Handler] struct {
	Name    string
	Context map[string]any
	Want    T
	WantErr string
}

// RunCommand builds the command plugin p from each case's context and checks the result.
func RunCommand[T plugin.Handler](t *testing.T, p plugin.Plugin, cases []Case[T]) {

	t.Helper()

	for _, tt := range cases {
		t.Run(tt.Name, func(t *testing.T) {
			h, err := BuildCommand(t, p, tt.Context)
			if tt.WantErr != `` {
				if err == nil || !strings.Contains(err.Error(), tt.WantErr) {
					t.Fatalf("got error %v, want one containing %q", err, tt.WantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got, ok := h.(T)
			if !ok {
				t.Fatalf("built a %T, want %T", h, tt.Want)
			}
			if !reflect.DeepEqual(got, tt.Want) {
				t.Errorf("got %+v, want %+v", got, tt.Want)
			}
		})
	}

}
