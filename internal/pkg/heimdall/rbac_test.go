package heimdall

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/babourine/x/pkg/config"

	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// noStore is a store plugin build accepts: it hands out no stores, and build never calls one.
type noStore struct{}

func (noStore) Commands() plugin.CommandStore { return nil }
func (noStore) Clusters() plugin.ClusterStore { return nil }
func (noStore) Jobs() plugin.JobStore         { return nil }

var noStorePlugin = plugin.StorePlugin(`none`, func() *noStore { return &noStore{} })

// prefix is an rbac plugin that lets a user run only queries that start with their name.
type prefix struct {
	Fail bool `yaml:"fail"` // Init fails
}

func (p *prefix) Init() error {
	if p.Fail {
		return errors.New(`prefix: told to fail`)
	}
	return nil
}

func (p *prefix) HasAccess(_ context.Context, user, query string) (bool, error) {
	return strings.HasPrefix(query, user), nil
}

var prefixPlugin = plugin.RBACPlugin(`prefix`, func() *prefix { return &prefix{} })

// buildConfig runs the server's startup up to start: parse, validate and build.
func buildConfig(t *testing.T, cfg string) (*Heimdall, error) {
	t.Helper()
	conf := filepath.Join(t.TempDir(), `heimdall.yaml`)
	if err := os.WriteFile(conf, []byte("store: {}\n"+cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	h := New(noStorePlugin, prefixPlugin)
	if err := config.LoadYAMLStrict(conf, h); err != nil {
		return h, err
	}
	if err := h.validate(); err != nil {
		return h, err
	}
	return h, h.build()
}

const rbacClusterConfig = `
rbac:
  - name: lake
    plugin: prefix
    context:
      fail: %FAIL%
clusters:
  - name: trino-0.0.1
    version: 0.0.1
    tags: [type:trino]
    rbac:
      - name: lake
        on_deny: block
  - name: warn-0.0.1
    version: 0.0.1
    tags: [type:warn]
    rbac:
      - name: lake
  - name: open-0.0.1
    version: 0.0.1
    tags: [type:open]
`

// build builds each rbac and hands every cluster the rbacs it lists, in order, each with its
// on_deny.
func TestBuildWiresClusterRBACs(t *testing.T) {

	h, err := buildConfig(t, strings.Replace(rbacClusterConfig, `%FAIL%`, `false`, 1))
	if err != nil {
		t.Fatalf("build: %v", err)
	}

	if got := len(h.Clusters[`open-0.0.1`].RBACs); got != 0 {
		t.Errorf("open-0.0.1 has %d rbacs, want 0", got)
	}

	rbacs := h.Clusters[`trino-0.0.1`].RBACs
	if len(rbacs) != 1 || rbacs[0].OnDeny != cluster.OnDenyBlock {
		t.Fatalf("trino-0.0.1 rbacs = %+v, want lake, on_deny block", rbacs)
	}
	if warn := h.Clusters[`warn-0.0.1`].RBACs; len(warn) != 1 || warn[0].OnDeny != cluster.OnDenyWarn || warn[0].AccessChecker == nil {
		t.Errorf("warn-0.0.1 rbacs = %+v, want lake built, on_deny warn", warn)
	}
	for query, want := range map[string]bool{`alice: select 1`: true, `select 1`: false} {
		got, err := rbacs[0].HasAccess(t.Context(), `alice`, query)
		if err != nil || got != want {
			t.Errorf("HasAccess(alice, %q) = %v, %v; want %v, nil", query, got, err, want)
		}
	}

}

// An rbac whose Init fails stops the server from starting, and the error names the rbac.
func TestBuildFailsOnRBACInit(t *testing.T) {
	_, err := buildConfig(t, strings.Replace(rbacClusterConfig, `%FAIL%`, `true`, 1))
	if want := `rbac lake: plugin rbac.prefix: prefix: told to fail`; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("build: got %v, want an error containing %q", err, want)
	}
}
