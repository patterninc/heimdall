package plugin

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	heimdallContext "github.com/patterninc/heimdall/pkg/context"
	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/job"
)

// echo is a command plugin written the way a new plugin is written: a struct with yaml tags,
// an optional Init, and no constructor beyond returning defaults.
type echo struct {
	Greeting string `yaml:"greeting"`
	Times    int    `yaml:"times"`
	inited   bool
}

var errBadTimes = errors.New(`times must be positive`)

func (e *echo) Init() error {
	if e.Times <= 0 {
		return errBadTimes
	}
	e.inited = true
	return nil
}

func (e *echo) Execute(context.Context, *Runtime, *job.Job, *cluster.Cluster) error { return nil }
func (e *echo) Cleanup(context.Context, string, *cluster.Cluster) error             { return nil }

var echoPlugin = CommandPlugin(`echo`, func() *echo { return &echo{Greeting: `hello`, Times: 1} })

// commandNamed is an echo plugin registered under another name.
func commandNamed(name string) Plugin {
	return CommandPlugin(name, func() *echo { return &echo{Times: 1} })
}

func ctxOf(m map[string]any) *heimdallContext.Context {
	c := heimdallContext.Context(m)
	return &c
}

func newRegistry(t *testing.T, plugins ...Plugin) *Registry {
	t.Helper()
	r, err := NewRegistry(plugins...)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestCommandConfiguresPlugin(t *testing.T) {
	r := newRegistry(t, echoPlugin)

	t.Run(`defaults without context`, func(t *testing.T) {
		h, err := r.NewCommand(`echo`, nil)
		if err != nil {
			t.Fatal(err)
		}
		if e := h.(*echo); e.Greeting != `hello` || e.Times != 1 || !e.inited {
			t.Errorf("got %+v, want the defaults, initialised", e)
		}
	})

	t.Run(`context overrides defaults`, func(t *testing.T) {
		h, err := r.NewCommand(`echo`, ctxOf(map[string]any{`greeting`: `hi`, `times`: 3}))
		if err != nil {
			t.Fatal(err)
		}
		if e := h.(*echo); e.Greeting != `hi` || e.Times != 3 || !e.inited {
			t.Errorf("got %+v, want greeting hi, times 3, initialised", e)
		}
	})

	t.Run(`each command gets its own instance`, func(t *testing.T) {
		a, _ := r.NewCommand(`echo`, ctxOf(map[string]any{`times`: 2}))
		b, _ := r.NewCommand(`echo`, nil)
		if a == b || a.(*echo).Times == b.(*echo).Times {
			t.Error("two commands share one plugin instance")
		}
	})

	t.Run(`unknown context key`, func(t *testing.T) {
		_, err := r.NewCommand(`echo`, ctxOf(map[string]any{`greting`: `typo`}))
		if err == nil || !strings.Contains(err.Error(), `greting`) || !strings.Contains(err.Error(), `command.echo`) {
			t.Errorf("got %v, want an error naming the plugin and the unknown key", err)
		}
	})

	t.Run(`Init error`, func(t *testing.T) {
		_, err := r.NewCommand(`echo`, ctxOf(map[string]any{`times`: 0}))
		if !errors.Is(err, errBadTimes) {
			t.Errorf("got %v, want %v", err, errBadTimes)
		}
	})
}

// value is a Handler implemented on a value, so its constructor returns a non-pointer that
// can't be configured.
type value struct{}

func (value) Execute(context.Context, *Runtime, *job.Job, *cluster.Cluster) error { return nil }
func (value) Cleanup(context.Context, string, *cluster.Cluster) error             { return nil }

// CheckCommand decodes a command's settings the way NewCommand does, but never runs Init: it is
// what `heimdall validate` uses, and a plugin's Init may do I/O.
func TestCheckCommand(t *testing.T) {
	r := newRegistry(t, echoPlugin)
	tests := []struct {
		name    string
		ref     string
		context map[string]any
		wantErr string // `` for success
	}{
		{`valid settings`, `echo`, map[string]any{`greeting`: `hi`, `times`: 3}, ``},
		{`no settings`, `echo`, nil, ``},
		{`settings only Init rejects`, `echo`, map[string]any{`times`: 0}, ``},
		{`unknown key`, `echo`, map[string]any{`greting`: `typo`}, `plugin command.echo: context: yaml: unmarshal errors:`},
		{`wrong type`, `echo`, map[string]any{`times`: `three`}, `cannot unmarshal`},
		{`unknown plugin`, `nope`, nil, `unknown command plugin "nope"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := r.CheckCommand(tt.ref, ctxOf(tt.context))
			switch {
			case tt.wantErr == `` && err != nil:
				t.Errorf("got %v, want no error", err)
			case tt.wantErr != `` && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Errorf("got %v, want an error containing %q", err, tt.wantErr)
			}
		})
	}
}

func TestCommandRejectsNonPointer(t *testing.T) {
	r := newRegistry(t, CommandPlugin(`value`, func() value { return value{} }))
	if _, err := r.NewCommand(`value`, nil); err == nil || !strings.Contains(err.Error(), `pointer`) {
		t.Errorf("got %v, want an error saying the constructor must return a pointer", err)
	}
}

type nilHandler struct {
	Greeting string `yaml:"greeting"`
}

func (*nilHandler) Execute(context.Context, *Runtime, *job.Job, *cluster.Cluster) error { return nil }
func (*nilHandler) Cleanup(context.Context, string, *cluster.Cluster) error             { return nil }

func TestCommandRejectsNilPointer(t *testing.T) {
	r := newRegistry(t, CommandPlugin(`nilptr`, func() *nilHandler { return nil }))

	t.Run(`CheckCommand without context`, func(t *testing.T) {
		if err := r.CheckCommand(`nilptr`, nil); err == nil || !strings.Contains(err.Error(), `non-nil pointer`) {
			t.Errorf("got %v, want an error saying the constructor must return a non-nil pointer", err)
		}
	})

	t.Run(`CheckCommand with context`, func(t *testing.T) {
		if err := r.CheckCommand(`nilptr`, ctxOf(map[string]any{`greeting`: `hi`})); err == nil || !strings.Contains(err.Error(), `non-nil pointer`) {
			t.Errorf("got %v, want an error saying the constructor must return a non-nil pointer", err)
		}
	})

	t.Run(`NewCommand without context`, func(t *testing.T) {
		if _, err := r.NewCommand(`nilptr`, nil); err == nil || !strings.Contains(err.Error(), `non-nil pointer`) {
			t.Errorf("got %v, want an error saying the constructor must return a non-nil pointer", err)
		}
	})

	t.Run(`NewCommand with context`, func(t *testing.T) {
		if _, err := r.NewCommand(`nilptr`, ctxOf(map[string]any{`greeting`: `hi`})); err == nil || !strings.Contains(err.Error(), `non-nil pointer`) {
			t.Errorf("got %v, want an error saying the constructor must return a non-nil pointer", err)
		}
	})
}

func TestResolve(t *testing.T) {
	r := newRegistry(t, echoPlugin, commandNamed(`ping`))
	tests := []struct {
		ref     string
		want    string // the resolved ID, or a fragment of the error
		wantErr bool
	}{
		{`echo`, `command.echo`, false},
		{`command.echo`, `command.echo`, false},
		{`other.echo`, `plugin other.echo has kind other, want command`, true},
		{`ehco`, `unknown command plugin "ehco"; available: echo, ping`, true},
		{`command.ehco`, `unknown command plugin "command.ehco"`, true},
	}
	for _, tt := range tests {
		t.Run(tt.ref, func(t *testing.T) {
			p, err := r.Resolve(KindCommand, tt.ref)
			switch {
			case tt.wantErr && (err == nil || !strings.Contains(err.Error(), tt.want)):
				t.Errorf("got error %v, want one containing %q", err, tt.want)
			case !tt.wantErr && err != nil:
				t.Errorf("got error %v", err)
			case !tt.wantErr && p.ID() != tt.want:
				t.Errorf("resolved to %s, want %s", p.ID(), tt.want)
			}
		})
	}

	if _, err := newRegistry(t).Resolve(KindCommand, `echo`); err == nil || !strings.Contains(err.Error(), `available: none`) {
		t.Errorf("empty registry: got %v, want it to say none are available", err)
	}
}

func TestNewRegistryRejects(t *testing.T) {
	tests := []struct {
		name    string
		plugins []Plugin
		want    string
	}{
		{`duplicate ID`, []Plugin{echoPlugin, commandNamed(`echo`)}, `command.echo is registered twice`},
		{`empty name`, []Plugin{commandNamed(``)}, `must be non-empty`},
		{`dotted name`, []Plugin{commandNamed(`a.b`)}, `contain no "."`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := NewRegistry(tt.plugins...); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("got %v, want an error containing %q", err, tt.want)
			}
		})
	}
}

// Loading a real .so needs a plugin built with the test binary's exact flags; e2e covers that
// against the docker image. These cover the directory handling around it.
func TestLoadDir(t *testing.T) {
	t.Run(`missing directory`, func(t *testing.T) {
		if err := newRegistry(t).LoadDir(filepath.Join(t.TempDir(), `nope`)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("got %v, want %v", err, os.ErrNotExist)
		}
	})

	t.Run(`ignores what isn't a .so file`, func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, `README.md`), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(dir, `sub.so`), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := newRegistry(t).LoadDir(dir); err != nil {
			t.Errorf("got %v", err)
		}
	})

	t.Run(`names the bad file`, func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, `broken.so`), []byte(`not a plugin`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := newRegistry(t).LoadDir(dir); err == nil || !strings.HasPrefix(err.Error(), `broken.so: `) {
			t.Errorf("got %v, want an error starting with the file name", err)
		}
	})

	t.Run(`walks subdirectories`, func(t *testing.T) {
		dir := t.TempDir()
		kindDir := filepath.Join(dir, `command`)
		if err := os.Mkdir(kindDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(kindDir, `broken.so`), []byte(`not a plugin`), 0o600); err != nil {
			t.Fatal(err)
		}
		want := filepath.Join(`command`, `broken.so`) + `: `
		if err := newRegistry(t).LoadDir(dir); err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("got %v, want an error starting with %q", err, want)
		}
	})
}

func TestAddExternal(t *testing.T) {
	r := newRegistry(t, echoPlugin)
	replacement := CommandPlugin(`echo`, func() *echo { return &echo{Greeting: `from the .so`, Times: 1} })

	if err := r.addExternal(replacement, `echo.so`); err != nil {
		t.Fatalf("a .so replacing a compiled-in plugin: %v", err)
	}
	if h, err := r.NewCommand(`echo`, nil); err != nil {
		t.Fatal(err)
	} else if got := h.(*echo).Greeting; got != `from the .so` {
		t.Errorf("built the plugin greeting %q, want the .so plugin's", got)
	}

	if err := r.addExternal(replacement, `other.so`); err == nil || !strings.Contains(err.Error(), `also in echo.so`) {
		t.Errorf("two .so files with one ID: got %v, want an error naming the first file", err)
	}
}
