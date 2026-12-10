package proxy

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/patterninc/heimdall/pkg/plugin"
)

// The target must be an absolute http or https URL.
func TestInit(t *testing.T) {
	tests := []struct {
		target string
		ok     bool
	}{
		{`http://localhost:9091`, true},
		{`https://metrics.example.com/base`, true},
		{``, false},
		{`localhost:9091`, false},
		{`/metrics`, false},
		{`ftp://host`, false},
		{`http://`, false},
	}
	for _, tt := range tests {
		err := (&Proxy{Target: tt.target}).Init()
		if (err == nil) != tt.ok || (err != nil && !errors.Is(err, ErrTargetInvalid)) {
			t.Errorf("Init(%q) = %v, want ok=%v", tt.target, err, tt.ok)
		}
	}
}

// A request reaches the target with its method, path, query and body, and X-Forwarded-* set; the
// target's answer comes back as it was.
func TestProxyForwards(t *testing.T) {

	var got *http.Request
	var gotBody string
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got, gotBody = r, string(body)
		w.Header().Set(`X-From`, `target`)
		w.WriteHeader(http.StatusTeapot)
		io.WriteString(w, `from target`)
	}))
	defer target.Close()

	p := &Proxy{Target: target.URL + `/base`}
	if err := p.Init(); err != nil {
		t.Fatal(err)
	}
	handler, err := p.Handler(plugin.Host{})
	if err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(handler)
	defer srv.Close()

	resp, err := http.Post(srv.URL+`/metrics?name=x`, `text/plain`, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusTeapot || string(body) != `from target` || resp.Header.Get(`X-From`) != `target` {
		t.Errorf("response %d %q (X-From %q), want the target's 418 %q", resp.StatusCode, body, resp.Header.Get(`X-From`), `from target`)
	}
	if got == nil {
		t.Fatal("target got no request")
	}
	if got.Method != http.MethodPost || got.URL.Path != `/base/metrics` || got.URL.RawQuery != `name=x` || gotBody != `` {
		t.Errorf("target got %s %s?%s, want POST /base/metrics?name=x", got.Method, got.URL.Path, got.URL.RawQuery)
	}
	if got.Header.Get(`X-Forwarded-For`) == `` || got.Header.Get(`X-Forwarded-Proto`) != `http` {
		t.Errorf("X-Forwarded-For %q, -Proto %q; want both set", got.Header.Get(`X-Forwarded-For`), got.Header.Get(`X-Forwarded-Proto`))
	}

}
