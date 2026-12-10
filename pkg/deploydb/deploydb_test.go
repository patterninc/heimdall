package deploydb

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/patterninc/heimdall/pkg/plugin"
)

// noStores is a Storer whose stores are never used: deploydb only deploys.
type noStores struct{}

func (noStores) Commands() plugin.CommandStore { return nil }
func (noStores) Clusters() plugin.ClusterStore { return nil }
func (noStores) Jobs() plugin.JobStore         { return nil }

// recorder is a store plugin that deploys by recording what it was asked to deploy.
type recorder struct {
	DSN string `yaml:"dsn"`
	noStores
	fail error
}

func (r *recorder) Deploy(_ context.Context, listFile string) error {
	deployed = append(deployed, r.DSN+` `+listFile)
	return r.fail
}

// noDeploy is a store plugin that can't deploy.
type noDeploy struct {
	DSN string `yaml:"dsn"`
	noStores
}

var (
	deployed       []string
	recorderPlugin = plugin.StorePlugin(`recorder`, func() *recorder { return &recorder{} })
	failingPlugin  = plugin.StorePlugin(`failing`, func() *recorder { return &recorder{fail: errors.New(`script 2 failed`)} })
	noDeployPlugin = plugin.StorePlugin(`nodeploy`, func() *noDeploy { return &noDeploy{} })
)

func writeConfig(t *testing.T, config string) string {
	t.Helper()
	conf := filepath.Join(t.TempDir(), `heimdall.yaml`)
	if err := os.WriteFile(conf, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	return conf
}

// deploydb reads the store section of a heimdall config, builds the build's store with it, and
// has the store deploy the list file. The rest of the config is heimdall's and is ignored.
func TestRun(t *testing.T) {

	heimdallConfig := writeConfig(t, `
store:
  dsn: postgres://db
commands:
  - name: ping
`)

	tests := []struct {
		name    string
		args    []string
		store   plugin.Plugin
		want    []string // deployed
		wantErr string
	}{
		{`deploys with the store`, []string{`-conf`, heimdallConfig, `schema.lst`}, recorderPlugin, []string{`postgres://db schema.lst`}, ``},
		{`no list file`, []string{`-conf`, heimdallConfig}, recorderPlugin, nil, `usage: deploydb`},
		{`two list files`, []string{`-conf`, heimdallConfig, `a.lst`, `b.lst`}, recorderPlugin, nil, `usage: deploydb`},
		{`unknown flag`, []string{`-nope`, `schema.lst`}, recorderPlugin, nil, `usage: deploydb`},
		{`missing config`, []string{`-conf`, filepath.Join(t.TempDir(), `none.yaml`), `schema.lst`}, recorderPlugin, nil, `config:`},
		{`no store section`, []string{`-conf`, writeConfig(t, "commands: []\n"), `schema.lst`}, recorderPlugin, nil, `store: is required`},
		{`unknown store setting`, []string{`-conf`, writeConfig(t, "store:\n  nope: 1\n"), `schema.lst`}, recorderPlugin, nil, `store: plugin store.recorder: context:`},
		{`store can't deploy`, []string{`-conf`, heimdallConfig, `schema.lst`}, noDeployPlugin, nil, `store plugin store.nodeploy can't deploy a schema`},
		{`deploy fails`, []string{`-conf`, heimdallConfig, `schema.lst`}, failingPlugin, []string{`postgres://db schema.lst`}, `script 2 failed`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			deployed = nil
			err := run(context.Background(), tt.args, tt.store)
			if tt.wantErr == `` && err != nil {
				t.Fatalf("run: %v", err)
			}
			if tt.wantErr != `` && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("got %v, want an error containing %q", err, tt.wantErr)
			}
			if strings.Join(deployed, `|`) != strings.Join(tt.want, `|`) {
				t.Errorf("deployed %q, want %q", deployed, tt.want)
			}
		})
	}

}
