package heimdall

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/babourine/x/pkg/config"

	"github.com/patterninc/heimdall/internal/pkg/janitor"
)

// heimdall starts from janitor.New(), and a janitor section in config overrides only the settings
// it names: the rest keep their defaults.
func TestJanitorConfigKeepsDefaults(t *testing.T) {

	if got, want := New().Janitor, janitor.New(); !reflect.DeepEqual(got, want) {
		t.Errorf("New().Janitor = %+v, want janitor.New() %+v", *got, *want)
	}

	conf := filepath.Join(t.TempDir(), `heimdall.yaml`)
	if err := os.WriteFile(conf, []byte("janitor:\n  clean_interval: 5\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := New()
	if err := config.LoadYAMLStrict(conf, h); err != nil {
		t.Fatal(err)
	}

	want := *janitor.New()
	want.CleanInterval = 5
	if !reflect.DeepEqual(*h.Janitor, want) {
		t.Errorf("janitor after config = %+v, want %+v", *h.Janitor, want)
	}

}
