package context

import (
	"encoding/json"
	"reflect"
	"strings"
	"sync"
	"testing"

	"gopkg.in/yaml.v3"
)

// marshal returns c's JSON as a generic value, the way an API client sees it.
func marshal(t *testing.T, c Context) any {
	t.Helper()
	data, err := json.Marshal(c)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatalf("unmarshal %s: %v", data, err)
	}
	return v
}

func TestMarshalJSONRedacts(t *testing.T) {
	tests := []struct {
		name string
		in   Context
		want any
	}{
		{
			name: `default keys`,
			in:   Context{`password`: `p`, `token`: `t`, `private_key`: `k`, `host`: `db`},
			want: map[string]any{`password`: redactedValue, `token`: redactedValue, `private_key`: redactedValue, `host`: `db`},
		},
		{
			name: `case-insensitive`,
			in:   Context{`Password`: `p`, `TOKEN`: `t`},
			want: map[string]any{`Password`: redactedValue, `TOKEN`: redactedValue},
		},
		{
			name: `nested map`,
			in:   Context{`db`: map[string]any{`user`: `u`, `password`: `p`}},
			want: map[string]any{`db`: map[string]any{`user`: `u`, `password`: redactedValue}},
		},
		{
			name: `array of maps`,
			in:   Context{`hosts`: []any{map[string]any{`name`: `a`, `token`: `t`}, `plain`}},
			want: map[string]any{`hosts`: []any{map[string]any{`name`: `a`, `token`: redactedValue}, `plain`}},
		},
		{
			name: `whole value redacted, not just strings`,
			in:   Context{`password`: map[string]any{`nested`: `secret`}},
			want: map[string]any{`password`: redactedValue},
		},
		{
			name: `nil`,
			in:   nil,
			want: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := marshal(t, tt.in); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("MarshalJSON = %#v, want %#v", got, tt.want)
			}
		})
	}
}

func TestMarshalJSONDoesNotMutate(t *testing.T) {
	c := Context{`password`: `p`, `db`: map[string]any{`token`: `t`}}
	marshal(t, c)
	if c[`password`] != `p` || c[`db`].(map[string]any)[`token`] != `t` {
		t.Errorf("MarshalJSON changed the context: %#v", c)
	}
}

// String and Unmarshal feed the database and plugins, so they must keep real values.
func TestInternalUsesKeepSecrets(t *testing.T) {
	c := &Context{`password`: `p`, `host`: `db`}

	t.Run(`String`, func(t *testing.T) {
		var got map[string]any
		if err := json.Unmarshal([]byte(c.String()), &got); err != nil {
			t.Fatalf("String() isn't JSON: %v", err)
		}
		if got[`password`] != `p` {
			t.Errorf("String() = %s, want the real password", c.String())
		}
	})

	t.Run(`Unmarshal`, func(t *testing.T) {
		var got struct {
			Password string `json:"password"`
		}
		if err := c.Unmarshal(&got); err != nil {
			t.Fatalf("Unmarshal: %v", err)
		}
		if got.Password != `p` {
			t.Errorf("Unmarshal password = %q, want p", got.Password)
		}
	})

	t.Run(`nil String`, func(t *testing.T) {
		var nilCtx *Context
		if s := nilCtx.String(); s != `` {
			t.Errorf("nil String() = %q, want empty", s)
		}
	})
}

func TestNewIsUnredactedDeepCopy(t *testing.T) {
	src := Context{`password`: `p`, `db`: map[string]any{`host`: `a`}}

	for name, in := range map[string]any{`value`: src, `pointer`: &src} {
		t.Run(name, func(t *testing.T) {
			c := New(in)
			if (*c)[`password`] != `p` {
				t.Errorf("New redacted the copy: %#v", *c)
			}
			(*c)[`db`].(map[string]any)[`host`] = `changed`
			if src[`db`].(map[string]any)[`host`] != `a` {
				t.Errorf("New shares nested maps with its source")
			}
		})
	}

	t.Run(`struct`, func(t *testing.T) {
		c := New(struct {
			Token string `json:"token"`
		}{Token: `t`})
		if (*c)[`token`] != `t` {
			t.Errorf("New(struct) = %#v, want token t", *c)
		}
	})
}

func TestAddSensitiveKeys(t *testing.T) {
	// the registry is global and can't be reset, so use names no other test uses
	AddSensitiveKeys([]string{`  ctxtest_Api_Secret `, ``, `   `})

	got := marshal(t, Context{`ctxtest_api_secret`: `s`, `CTXTEST_API_SECRET`: `s`})
	want := map[string]any{`ctxtest_api_secret`: redactedValue, `CTXTEST_API_SECRET`: redactedValue}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("after AddSensitiveKeys, MarshalJSON = %#v, want %#v", got, want)
	}
	if _, found := sensitiveKeys[``]; found {
		t.Errorf("AddSensitiveKeys registered a blank key")
	}
}

// WHAT: the sensitive-keys registry is safe to read while it's being extended. Either freeze it
// after startup (build the set during startup, hand it to the API layer) or swap it
// copy-on-write:
//
//	var sensitiveKeys atomic.Pointer[map[string]struct{}]
//	func AddSensitiveKeys(keys []string) { /* copy current map, add keys, Store the copy */ }
//	func isSensitiveKey(key string) bool { _, ok := (*sensitiveKeys.Load())[strings.ToLower(key)]; return ok }
//
// WHY: AddSensitiveKeys writes a plain package map that every API response reads. Low severity
// today: it's only called from Heimdall.Init, before the server starts. It becomes a real data
// race (and a crash: "concurrent map read and map write") as soon as config can be reloaded,
// or when two Heimdall instances share a process, as tests do.
func TestWantSensitiveKeysConcurrentSafe(t *testing.T) {
	t.Skip("want: sensitive-keys registry safe for concurrent use")

	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range 50 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			AddSensitiveKeys([]string{`ctxtest_race_key`})
		}()
		go func() {
			defer wg.Done()
			<-start
			if _, err := json.Marshal(Context{`password`: i}); err != nil {
				t.Errorf("marshal: %v", err)
			}
		}()
	}
	close(start)
	wg.Wait()
}

// WHAT: redaction also covers common secret names without per-deployment config: `secret` joins
// the defaults, and keys ending in a sensitive suffix match too:
//
//	var sensitiveSuffixes = []string{`_password`, `_token`, `_secret`, `_key`}
//	func isSensitiveKey(key string) bool {
//		key = strings.ToLower(key)
//		if _, ok := sensitiveKeys[key]; ok { return true }
//		for _, s := range sensitiveSuffixes { if strings.HasSuffix(key, s) { return true } }
//		return false
//	}
//
// WHY: only exact names are redacted today, so `secret`, `api_key`, `client_secret` and
// `aws_secret_access_key` in a command or cluster context come back in plain text from
// GET /command/{id} and /cluster/{id}, unless every deployment remembers to list them in
// sensitive_context_keys. A secure default beats a config checklist.
func TestWantRedactsCommonSecretNames(t *testing.T) {
	t.Skip("want: redaction covers secret and *_password/_token/_secret/_key")

	in := Context{`secret`: `s`, `api_key`: `k`, `client_secret`: `s`, `aws_secret_access_key`: `k`, `db_password`: `p`, `github_token`: `t`}
	got := marshal(t, in).(map[string]any)
	for key := range in {
		if got[key] != redactedValue {
			t.Errorf("%s = %v, want %s", key, got[key], redactedValue)
		}
	}
}

// YAML output (heimdall print) redacts with the same rules as the JSON API: built-in keys, at any
// depth, and keys registered through AddSensitiveKeys.
func TestMarshalYAMLRedacts(t *testing.T) {
	AddSensitiveKeys([]string{`ctxtest_yaml_secret`})
	c := Context{
		`host`:                `db.local`,
		`password`:            `pw-top`,
		`nested`:              map[string]any{`token`: `tok-nested`, `port`: 5432},
		`list`:                []any{map[string]any{`private_key`: `key-in-list`}},
		`ctxtest_yaml_secret`: `custom-value`,
	}
	out, err := yaml.Marshal(c)
	if err != nil {
		t.Fatalf("yaml.Marshal: %v", err)
	}
	for _, secret := range []string{`pw-top`, `tok-nested`, `key-in-list`, `custom-value`} {
		if strings.Contains(string(out), secret) {
			t.Errorf("YAML contains %q:\n%s", secret, out)
		}
	}
	for _, kept := range []string{`db.local`, `5432`} {
		if !strings.Contains(string(out), kept) {
			t.Errorf("YAML lacks %q:\n%s", kept, out)
		}
	}
	if c[`password`] != `pw-top` {
		t.Errorf("MarshalYAML changed the context itself: password = %v", c[`password`])
	}
}

// A context loaded from YAML is redacted all the way down, including under a key that YAML reads
// as a number.
func TestMarshalYAMLRedactsLoadedContext(t *testing.T) {
	var c Context
	if err := yaml.Unmarshal([]byte("ports:\n  8080:\n    password: pw-under-int-key\n  name: web\n"), &c); err != nil {
		t.Fatalf("yaml.Unmarshal: %v", err)
	}

	out, err := yaml.Marshal(c)
	if err != nil {
		t.Fatalf("yaml.Marshal: %v", err)
	}
	if strings.Contains(string(out), `pw-under-int-key`) {
		t.Errorf("YAML contains the password:\n%s", out)
	}
	if !strings.Contains(string(out), `web`) {
		t.Errorf("YAML lacks a value that isn't secret:\n%s", out)
	}
}

// YAML allows keys that aren't strings (true, 1.5, 8080); JSON doesn't. A context loaded from YAML
// turns every key into a string, at any depth, so it can be saved, handed to its plugin and returned
// by the API.
func TestYAMLContextKeysAreStrings(t *testing.T) {
	var c Context
	src := `
flags:
  true: on
  1.5: ratio
  8080: port
nodes:
  - 1: first
    secrets:
      password: pw-in-a-list
`
	if err := yaml.Unmarshal([]byte(src), &c); err != nil {
		t.Fatalf("yaml.Unmarshal: %v", err)
	}

	want := map[string]any{
		`flags`: map[string]any{`true`: `on`, `1.5`: `ratio`, `8080`: `port`},
		`nodes`: []any{map[string]any{`1`: `first`, `secrets`: map[string]any{`password`: `pw-in-a-list`}}},
	}
	if !reflect.DeepEqual(map[string]any(c), want) {
		t.Fatalf("decoded %#v, want %#v", map[string]any(c), want)
	}

	t.Run(`String saves it`, func(t *testing.T) {
		var back map[string]any
		if err := json.Unmarshal([]byte(c.String()), &back); err != nil {
			t.Fatalf("String() = %q: %v", c.String(), err)
		}
		if !reflect.DeepEqual(back, want) {
			t.Errorf("String() round trip = %#v, want %#v", back, want)
		}
	})

	t.Run(`Unmarshal hands it to a plugin`, func(t *testing.T) {
		var settings struct {
			Flags map[string]string `json:"flags"`
		}
		if err := c.Unmarshal(&settings); err != nil {
			t.Fatalf("Unmarshal: %v", err)
		}
		if settings.Flags[`true`] != `on` {
			t.Errorf("flags = %v", settings.Flags)
		}
	})

	t.Run(`API JSON redacts it`, func(t *testing.T) {
		data, err := json.Marshal(c)
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}
		if strings.Contains(string(data), `pw-in-a-list`) {
			t.Errorf("JSON contains the password: %s", data)
		}
	})
}

// Two keys that become the same string (1 and 1.0) would lose a value, so decoding fails and names
// the key. YAML itself only catches keys of the same type.
func TestYAMLContextKeysCollide(t *testing.T) {
	tests := []struct{ src, wantErr string }{
		{"ports:\n  web:\n    1: a\n    1.0: b\n", `ports: web: key "1" appears twice`},
		{"nodes:\n  - 1e3: a\n    \"1000\": b\n", `nodes: [0]: key "1000" appears twice`},
	}
	for _, tt := range tests {
		var c Context
		err := yaml.Unmarshal([]byte(tt.src), &c)
		if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
			t.Errorf("%q: got %v, want an error containing %q", tt.src, err, tt.wantErr)
		}
	}
}
