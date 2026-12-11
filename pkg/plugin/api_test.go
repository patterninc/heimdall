package plugin

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/patterninc/heimdall/pkg/context"
)

// fakeExtension is an api plugin with one setting; Init rejects `bad`.
type fakeExtension struct {
	Setting string `yaml:"setting"`
}

func (f *fakeExtension) Init() error {
	if f.Setting == `bad` {
		return errors.New(`bad setting`)
	}
	return nil
}

func (f *fakeExtension) Handler(Host) (http.Handler, error) { return http.NotFoundHandler(), nil }

func apiRegistry(t *testing.T) *Registry {
	t.Helper()
	r, err := NewRegistry(
		APIPlugin(`fake`, func() *fakeExtension { return &fakeExtension{} }),
		IdentityPlugin(`header`, func() *fakeIdentifier { return &fakeIdentifier{} }),
	)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

type fakeIdentifier struct{}

func (*fakeIdentifier) Identify(*http.Request) (Caller, error) { return Caller{}, nil }

// An api entry needs a name, a path that starts with /, and an api plugin whose settings decode;
// Build also runs the plugin's Init.
func TestAPIResolveAndBuild(t *testing.T) {

	ctx := func(setting string) *context.Context { return &context.Context{`setting`: setting} }

	tests := []struct {
		name     string
		entry    API
		wantErr  string // from Resolve and Build both
		buildErr string // from Build only
	}{
		{`ok`, API{Name: `x`, Path: `/x`, Config: Config{Plugin: `fake`, Context: ctx(`ok`)}}, ``, ``},
		{`full id`, API{Name: `x`, Path: `/x/`, Config: Config{Plugin: `api.fake`}}, ``, ``},
		{`no name`, API{Path: `/x`, Config: Config{Plugin: `fake`}}, `api name is required`, ``},
		{`relative path`, API{Name: `x`, Path: `x`, Config: Config{Plugin: `fake`}}, `api path must start with /`, ``},
		{`no path`, API{Name: `x`, Config: Config{Plugin: `fake`}}, `api path must start with /`, ``},
		{`no plugin`, API{Name: `x`, Path: `/x`}, `plugin is required`, ``},
		{`unknown plugin`, API{Name: `x`, Path: `/x`, Config: Config{Plugin: `nope`}}, `unknown api plugin "nope"`, ``},
		{`other kind`, API{Name: `x`, Path: `/x`, Config: Config{Plugin: `identity.header`}}, `has kind identity, want api`, ``},
		{`unknown key`, API{Name: `x`, Path: `/x`, Config: Config{Plugin: `fake`, Context: &context.Context{`nope`: 1}}}, `field nope not found`, ``},
		{`init fails`, API{Name: `x`, Path: `/x`, Config: Config{Plugin: `fake`, Context: ctx(`bad`)}}, ``, `bad setting`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := apiRegistry(t)
			entry := tt.entry
			if err := entry.Resolve(r); !matches(err, tt.wantErr) {
				t.Errorf("Resolve: %v, want %q", err, tt.wantErr)
			}
			want := tt.wantErr
			if want == `` {
				want = tt.buildErr
			}
			err := entry.Build(r)
			if !matches(err, want) {
				t.Errorf("Build: %v, want %q", err, want)
			}
			if err == nil && entry.Extension == nil {
				t.Error("Build left Extension nil")
			}
		})
	}

}

func matches(err error, want string) bool {
	if want == `` {
		return err == nil
	}
	return err != nil && strings.Contains(err.Error(), want)
}

type plainStorer struct{}

func (plainStorer) Commands() CommandStore { return nil }
func (plainStorer) Clusters() ClusterStore { return nil }
func (plainStorer) Jobs() JobStore         { return nil }

type sqlStorer struct {
	plainStorer
	db *sql.DB
}

func (s sqlStorer) DB() (*sql.DB, error) { return s.db, nil }

// A SQL store hands its database to plugins; any other store says it has none.
func TestStoreDB(t *testing.T) {

	if _, err := NewStore(plainStorer{}).DB(); !errors.Is(err, ErrNotSQLStore) {
		t.Errorf("DB of a store that isn't SQL: %v, want ErrNotSQLStore", err)
	}

	db := &sql.DB{}
	if got, err := NewStore(sqlStorer{db: db}).DB(); err != nil || got != db {
		t.Errorf("DB = %p, %v; want the store's %p", got, err, db)
	}

}

// Printing an api entry shows its config with secrets hidden, as the store section does: sensitive
// keys, and the password inside a URL, such as a proxy's target, while the rest stays visible.
func TestAPIPrintRedacts(t *testing.T) {

	a := &API{Name: `metrics`, Path: `/metrics`, Config: Config{Plugin: `proxy`, Context: ctxOf(map[string]any{
		`target`:   `http://svc:s3cret@exporter:9091/base`,
		`password`: `s3cret`,
		`backups`:  []any{`https://svc:s3cret@backup:9091`},
	})}}

	y, err := yaml.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	j, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}

	for format, out := range map[string]string{`yaml`: string(y), `json`: string(j)} {
		if strings.Contains(out, `s3cret`) {
			t.Errorf("%s leaks a secret:\n%s", format, out)
		}
		for _, kept := range []string{`metrics`, `/metrics`, `proxy`, `svc:REDACTED@exporter:9091/base`, `backup:9091`} {
			if !strings.Contains(out, kept) {
				t.Errorf("%s lost %q:\n%s", format, kept, out)
			}
		}
	}

	// printing doesn't change what the plugin is built with
	if got := (*a.Context)[`target`]; got != `http://svc:s3cret@exporter:9091/base` {
		t.Errorf("target is now %v", got)
	}

}
