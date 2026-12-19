package heimdall

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// secrets planted in the print test config; none may appear in `heimdall print` output
const (
	printContextPassword = `ctx-secret-pw`
	printCustomSecret    = `custom-secret-value`
	printDSNPassword     = `dsn-secret-pw`
	printRangerPassword  = `ranger-secret-pw`
)

// printConfig has no commands or identity: print loads no plugins anyway (see
// TestPrintLoadsNoPlugins). The store is only configured, never connected to, and Ranger never synced.
const printConfig = `
plugin_directory: %PLUGINS%
sensitive_context_keys:
  - printtest_api_secret
store:
  connection_string: "postgres://heimdall:` + printDSNPassword + `@127.0.0.1:5433/heimdall?sslmode=disable"
  max_open_conns: 7
clusters:
  - name: print-cluster-0.0.1
    version: 0.0.1
    status: active
    context:
      host: db.local
      password: ` + printContextPassword + `
      printtest_api_secret: ` + printCustomSecret + `
    tags:
      - type:print
rbac:
  - name: lake
    plugin: ranger
    context:
      client:
        endpoint: https://ranger.local
        username: svc-heimdall
        password: ` + printRangerPassword + `
`

// runPrint writes printConfig to a temp file and returns the stdout of `heimdall print`.
func runPrint(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	conf := filepath.Join(dir, `heimdall.yaml`)
	plugins := filepath.Join(dir, `plugins`)
	if err := os.Mkdir(plugins, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(conf, []byte(strings.ReplaceAll(printConfig, `%PLUGINS%`, plugins)), 0o600); err != nil {
		t.Fatal(err)
	}

	var runErr error
	out := captureStdout(t, func() {
		runErr = New().Run([]string{`heimdall`, `print`, `-conf`, conf})
	})
	if runErr != nil {
		t.Fatalf("heimdall print: %v", runErr)
	}
	return out
}

// TestPrintRoundTrips pins that print shows the loaded config as YAML, so a redaction fix can't
// overcorrect into hiding everything.
func TestPrintRoundTrips(t *testing.T) {
	var got struct {
		Store struct {
			ConnectionString string `yaml:"connection_string"`
			MaxOpenConns     int    `yaml:"max_open_conns"`
		} `yaml:"store"`
		Clusters map[string]struct {
			Version string         `yaml:"version"`
			Context map[string]any `yaml:"context"`
		} `yaml:"clusters"`
		RBACs []struct {
			Name    string         `yaml:"name"`
			Plugin  string         `yaml:"plugin"`
			Context map[string]any `yaml:"context"`
		} `yaml:"rbac"`
	}
	out := runPrint(t)
	if err := yaml.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("print output isn't YAML: %v\n%s", err, out)
	}

	if got.Store.MaxOpenConns != 7 {
		t.Errorf("store.max_open_conns = %d, want 7", got.Store.MaxOpenConns)
	}
	if !strings.Contains(got.Store.ConnectionString, `@127.0.0.1:5433/heimdall`) {
		t.Errorf("store.connection_string = %q, want the host and database still visible", got.Store.ConnectionString)
	}
	cl, found := got.Clusters[`print-cluster-0.0.1`]
	if !found || cl.Version != `0.0.1` || cl.Context[`host`] != `db.local` {
		t.Errorf("clusters = %+v, want print-cluster-0.0.1 with version 0.0.1 and context host db.local", got.Clusters)
	}
	if len(got.RBACs) != 1 || got.RBACs[0].Name != `lake` || got.RBACs[0].Plugin != `ranger` ||
		!strings.Contains(fmt.Sprint(got.RBACs[0].Context), `svc-heimdall`) {
		t.Errorf("rbacs = %+v, want lake on ranger, its client username still visible", got.RBACs)
	}
}

// `heimdall print` redacts secrets the way the JSON API does. print is yaml.Marshal of the loaded
// config, and only Context's JSON form used to redact, so context passwords, custom
// sensitive_context_keys values and the store's database password printed in plain text: into terminals,
// CI logs and support threads. An rbac's context is redacted at any depth, such as Ranger's
// client.password.
func TestPrintRedactsSecrets(t *testing.T) {
	out := runPrint(t)
	for name, secret := range map[string]string{
		`context password`:             printContextPassword,
		`sensitive_context_keys value`: printCustomSecret,
		`store database password`:      printDSNPassword,
		`ranger client password`:       printRangerPassword,
	} {
		if strings.Contains(out, secret) {
			t.Errorf("print output contains the %s (%q)", name, secret)
		}
	}
}

// print shows the config without loading any plugin: the plugin directory, the identity plugin and
// a store plugin for the settings needn't exist. The identity section prints as written, with
// secrets in its context redacted.
func TestPrintLoadsNoPlugins(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, `heimdall.yaml`)
	config := `
plugin_directory: ` + filepath.Join(dir, `no-such-dir`) + `
store:
  no_such_setting: 1
identity:
  plugin: no-such-identity
  context:
    user_header: X-Heimdall-User
    password: ` + printContextPassword + `
`
	if err := os.WriteFile(conf, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}

	var runErr error
	out := captureStdout(t, func() {
		runErr = New().Run([]string{`heimdall`, `print`, `-conf`, conf})
	})
	if runErr != nil {
		t.Fatalf("heimdall print: %v", runErr)
	}
	if !strings.Contains(out, `plugin: no-such-identity`) || !strings.Contains(out, `X-Heimdall-User`) {
		t.Errorf("print doesn't show the identity section as written:\n%s", out)
	}
	if strings.Contains(out, printContextPassword) {
		t.Errorf("print leaked the identity context password:\n%s", out)
	}
}
