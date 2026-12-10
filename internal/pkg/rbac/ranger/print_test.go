package ranger

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// `heimdall print` marshals the loaded config, Ranger RBACs included: the client's endpoint and
// user stay visible, its password doesn't.
func TestClientMarshalYAMLRedactsPassword(t *testing.T) {
	r := &Ranger{Name: `ranger`, Client: NewClient(`https://ranger.local`, `svc-heimdall`, `s3cret`)}
	out, err := yaml.Marshal(r)
	if err != nil {
		t.Fatalf("yaml.Marshal: %v", err)
	}
	for _, want := range []string{`https://ranger.local`, `svc-heimdall`, `REDACTED`} {
		if !strings.Contains(string(out), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(string(out), `s3cret`) {
		t.Errorf("output contains the password:\n%s", out)
	}
}
