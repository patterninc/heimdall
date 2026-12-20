package plugin

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func storeSection(t *testing.T, doc string) *Store {
	t.Helper()
	var s Store
	if err := yaml.Unmarshal([]byte(doc), &s); err != nil {
		t.Fatal(err)
	}
	return &s
}

// The store section holds the store's settings directly. The build's one store plugin decodes
// them, strictly, at Resolve (no Init) and at Build (with Init), and Build hands out its stores.
func TestStoreSection(t *testing.T) {

	t.Run(`builds the build's store`, func(t *testing.T) {
		s := storeSection(t, `dsn: postgres://db`)
		r := newRegistry(t, memoPlugin, echoPlugin)
		if err := s.Resolve(r); err != nil {
			t.Fatal(err)
		}
		if err := s.Build(r); err != nil {
			t.Fatal(err)
		}
		_, isMemo := s.Jobs.(*memoJobs)
		if !isMemo || s.Commands == nil || s.Clusters == nil {
			t.Fatalf("stores %+v, want the memo plugin's", s)
		}
	})

	tests := []struct {
		name    string
		doc     string
		plugins []Plugin
		wantErr string
	}{
		{`unknown setting`, `nope: 1`, []Plugin{memoPlugin}, `plugin store.memo: context: yaml: unmarshal errors:`},
		{`no store plugin`, `dsn: x`, []Plugin{echoPlugin}, `no store plugin is registered`},
		{`two store plugins`, `dsn: x`, []Plugin{memoPlugin, StorePlugin(`other`, func() *memo { return &memo{} })}, `a build registers one store plugin, found 2: memo, other`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newRegistry(t, tt.plugins...)
			s := storeSection(t, tt.doc)
			for step, err := range map[string]error{`Resolve`: s.Resolve(r), `Build`: s.Build(r)} {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("%s: got %v, want an error containing %q", step, err, tt.wantErr)
				}
			}
		})
	}

}

// Printing the store section hides its secrets: sensitive keys, and the password inside a
// connection string, while the rest of a URL stays visible.
func TestStoreSectionRedacts(t *testing.T) {

	s := storeSection(t, `
dsn: postgres://heimdall:s3cret@db:5432/heimdall?sslmode=disable
kv_dsn: host=db password=s3cret
password: s3cret
replicas:
  - postgres://heimdall:s3cret@replica:5432/heimdall
shards:
  1: postgres://heimdall:s3cret@shard:5432/heimdall
  true: postgres://heimdall:s3cret@flag:5432/heimdall
  1.5: postgres://heimdall:s3cret@ratio:5432/heimdall
max_open_conns: 7
`)

	y, err := yaml.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	j, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}

	for format, out := range map[string]string{`yaml`: string(y), `json`: string(j)} {
		if strings.Contains(out, `s3cret`) {
			t.Errorf("%s leaks a secret:\n%s", format, out)
		}
		for _, kept := range []string{`heimdall:REDACTED@db:5432/heimdall`, `replica:5432`, `shard:5432`, `flag:5432`, `ratio:5432`, `7`} {
			if !strings.Contains(out, kept) {
				t.Errorf("%s lost %q:\n%s", format, kept, out)
			}
		}
	}

}

func TestRedactDSN(t *testing.T) {
	tests := []struct{ dsn, want string }{
		{`postgres://u:pw@h:5432/db?sslmode=disable`, `postgres://u:REDACTED@h:5432/db?sslmode=disable`},
		{`postgres://u@h/db?password=pw`, `postgres://u@h/db?password=REDACTED`},
		{`postgres://u@h/db`, `postgres://u@h/db`},
		{`host=h password=pw`, `REDACTED`},
		{`host=h dbname=db`, `host=h dbname=db`},
		{`postgres://u:s3%cret@h/db`, `REDACTED`},
		{`plain value`, `plain value`},
	}
	for _, tt := range tests {
		if got := redactDSN(tt.dsn); got != tt.want {
			t.Errorf("redactDSN(%q) = %q, want %q", tt.dsn, got, tt.want)
		}
	}
}

// deployingMemo is a memo store that can deploy: it records the list files it's given.
type deployingMemo struct {
	memo     `yaml:",inline"`
	deployed []string
}

func (d *deployingMemo) Deploy(_ context.Context, listFile string) error {
	d.deployed = append(d.deployed, d.DSN+` `+listFile)
	return nil
}

// Store.Deploy hands the list file to the built store, configured by the section, when the store
// is a Deployer, and names the store when it isn't.
func TestStoreSectionDeploy(t *testing.T) {

	t.Run(`a store that deploys`, func(t *testing.T) {
		var built *deployingMemo
		p := StorePlugin(`deploying`, func() *deployingMemo { built = &deployingMemo{}; return built })
		s := storeSection(t, `dsn: postgres://db`)
		if err := s.Build(newRegistry(t, p)); err != nil {
			t.Fatal(err)
		}
		if err := s.Deploy(context.Background(), `schema.lst`); err != nil {
			t.Fatal(err)
		}
		if want := []string{`postgres://db schema.lst`}; !slices.Equal(built.deployed, want) {
			t.Errorf("deployed %v, want %v", built.deployed, want)
		}
	})

	t.Run(`a store that doesn't`, func(t *testing.T) {
		s := storeSection(t, `dsn: postgres://db`)
		if err := s.Build(newRegistry(t, memoPlugin)); err != nil {
			t.Fatal(err)
		}
		err := s.Deploy(context.Background(), `schema.lst`)
		if want := `store plugin store.memo can't deploy a schema`; err == nil || err.Error() != want {
			t.Errorf("got %v, want %q", err, want)
		}
	})

}
