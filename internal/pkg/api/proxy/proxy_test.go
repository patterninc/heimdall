package proxy

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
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

// A target that isn't valid never shows up in the error with its password: Init's error reaches
// the startup log.
func TestInitErrorHidesPassword(t *testing.T) {
	for _, target := range []string{
		`htps://svc:s3cret@host`,      // wrong scheme
		`http://svc:s3cret@`,          // no host
		`http://svc:s3c%zzret@host`,   // doesn't parse: url.Parse's own error quotes it
		`//svc:s3cret@host/no-scheme`, // no scheme
	} {
		err := (&Proxy{Target: target}).Init()
		if !errors.Is(err, ErrTargetInvalid) {
			t.Errorf("Init(%q) = %v, want ErrTargetInvalid", target, err)
			continue
		}
		if strings.Contains(err.Error(), `s3c`) {
			t.Errorf("Init(%q) error leaks the password: %v", target, err)
		}
	}
}

// A request over heimdall's body limit is the client's mistake: 413, as on every other route. A
// target that can't be reached is the server's: 502.
func TestProxyErrors(t *testing.T) {

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.ReadAll(r.Body)
	}))
	defer target.Close()
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()

	tests := []struct {
		name   string
		target string
		body   string
		want   int
	}{
		{`body over the limit`, target.URL, strings.Repeat(`x`, 1024), http.StatusRequestEntityTooLarge},
		{`target unreachable`, gone.URL, `small`, http.StatusBadGateway},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := &Proxy{Target: tt.target}
			if err := p.Init(); err != nil {
				t.Fatal(err)
			}
			handler, err := p.Handler(plugin.Host{})
			if err != nil {
				t.Fatal(err)
			}
			// heimdall limits every plugin route's body the same way
			srv := httptest.NewServer(http.MaxBytesHandler(handler, 100))
			defer srv.Close()

			resp, err := http.Post(srv.URL+`/metrics`, `text/plain`, strings.NewReader(tt.body))
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != tt.want {
				t.Errorf("status %d, want %d", resp.StatusCode, tt.want)
			}
		})
	}

}
