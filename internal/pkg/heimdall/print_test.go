package heimdall

import (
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
)

// printConfig needs no plugins: no commands, no auth, and an empty plugin directory, so Init
// passes without any .so. The database is only configured, never connected to.
const printConfig = `
plugin_directory: %PLUGINS%
sensitive_context_keys:
  - printtest_api_secret
database:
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
		Database struct {
			MaxOpenConns int `yaml:"max_open_conns"`
		} `yaml:"database"`
		Clusters map[string]struct {
			Version string         `yaml:"version"`
			Context map[string]any `yaml:"context"`
		} `yaml:"clusters"`
	}
	out := runPrint(t)
	if err := yaml.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("print output isn't YAML: %v\n%s", err, out)
	}

	if got.Database.MaxOpenConns != 7 {
		t.Errorf("database.max_open_conns = %d, want 7", got.Database.MaxOpenConns)
	}
	cl, found := got.Clusters[`print-cluster-0.0.1`]
	if !found || cl.Version != `0.0.1` || cl.Context[`host`] != `db.local` {
		t.Errorf("clusters = %+v, want print-cluster-0.0.1 with version 0.0.1 and context host db.local", got.Clusters)
	}
}

// WHAT: `heimdall print` redacts secrets the same way the JSON API does. In pkg/context, give
// Context a YAML marshaller that reuses redactMap, and print the database DSN without its password:
//
//	func (c Context) MarshalYAML() (any, error) { return redactMap(c), nil }
//	// database.Database: MarshalYAML prints ConnectionString via url.Parse(dsn).Redacted()
//
// (Nothing else YAML-marshals a Context: auth.go marshals its raw config map, not a Context.)
// The same fix should cover RBAC (Ranger) credentials and add the missing
// duration.Duration MarshalYAML, so print output can be loaded back.
//
// WHY: print is yaml.Marshal(h), and Context only redacts in MarshalJSON. Context passwords,
// custom sensitive_context_keys values and the database password all print in plain text, and
// print output is exactly what ends up in terminals, CI logs and support threads.
func TestWantPrintRedactsSecrets(t *testing.T) {
	t.Skip("want: heimdall print redacts secrets")

	out := runPrint(t)
	for name, secret := range map[string]string{
		`context password`:             printContextPassword,
		`sensitive_context_keys value`: printCustomSecret,
		`database password`:            printDSNPassword,
	} {
		if strings.Contains(out, secret) {
			t.Errorf("print output contains the %s (%q)", name, secret)
		}
	}
}
