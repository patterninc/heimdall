package postgres

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/patterninc/heimdall/pkg/plugin"
)

// The store.postgres plugin is configured by the `store:` section. Building it opens no
// connection, so these tests need no database.
func TestPlugin(t *testing.T) {

	r, err := plugin.NewRegistry(Plugin)
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name       string
		section    string
		wantErr    string // from Build; empty: builds
		wantPool   int    // max_open_conns the store's database got
		resolveErr bool   // Resolve fails too: a bad setting, not a missing one
	}{
		{`settings`, "connection_string: postgres://h/db\nmax_open_conns: 7\n", ``, 7, false},
		{`no connection string`, "max_open_conns: 7\n", `connection_string is required`, 0, false},
		{`unknown setting`, "connection_string: postgres://h/db\nnope: 1\n", `field nope not found`, 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var s plugin.Store
			if err := yaml.Unmarshal([]byte(tt.section), &s); err != nil {
				t.Fatal(err)
			}

			if err := s.Resolve(r); (err != nil) != tt.resolveErr {
				t.Errorf("Resolve: %v, want error %v", err, tt.resolveErr)
			}

			err := s.Build(r)
			if tt.wantErr != `` {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("Build: got %v, want an error containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			jobs, ok := s.Jobs.(*jobStore)
			if !ok || s.Commands == nil || s.Clusters == nil {
				t.Fatalf("stores %+v, want the postgres store's", s)
			}
			if jobs.db.MaxOpenConns != tt.wantPool || jobs.db.ConnectionString != `postgres://h/db` {
				t.Errorf("database %q with max_open_conns %d, want postgres://h/db with %d", jobs.db.ConnectionString, jobs.db.MaxOpenConns, tt.wantPool)
			}
		})
	}

}

// store.postgres deploys: deploydb builds it from the store section and hands it the list file.
// A list file that doesn't exist fails before any connection, so this needs no database.
func TestPluginDeploys(t *testing.T) {
	r, err := plugin.NewRegistry(Plugin)
	if err != nil {
		t.Fatal(err)
	}
	var s plugin.Store
	if err := yaml.Unmarshal([]byte("connection_string: postgres://h/db\n"), &s); err != nil {
		t.Fatal(err)
	}
	if err := s.Build(r); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(t.TempDir(), `none.lst`)
	if err := s.Deploy(context.Background(), missing); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Deploy(%s): got %v, want the list file not found", missing, err)
	}
}
