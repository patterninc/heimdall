package database

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestRedactDSN(t *testing.T) {
	for _, tt := range []struct{ name, dsn, want string }{
		{`url with password`, `postgres://heimdall:s3cret@db:5432/heimdall?sslmode=disable`, `postgres://heimdall:REDACTED@db:5432/heimdall?sslmode=disable`},
		{`url without password`, `postgres://heimdall@db:5432/heimdall`, `postgres://heimdall@db:5432/heimdall`},
		{`url without user`, `postgres://db:5432/heimdall`, `postgres://db:5432/heimdall`},
		{`password in the query`, `postgres://db/heimdall?password=s3cret&sslmode=disable`, `postgres://db/heimdall?password=REDACTED&sslmode=disable`},
		{`url that doesn't parse`, `postgres://heimdall:s3%cret@db/heimdall`, `REDACTED`},
		{`query that doesn't parse`, `postgres://db/heimdall?password=s3%cret`, `REDACTED`},
		{`key=value with password`, `host=db user=heimdall password='s3 cret' dbname=heimdall`, `REDACTED`},
		{`key=value without password`, `host=db user=heimdall dbname=heimdall`, `host=db user=heimdall dbname=heimdall`},
		{`empty`, ``, ``},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := redactDSN(tt.dsn); got != tt.want {
				t.Errorf("redactDSN(%q) = %q, want %q", tt.dsn, got, tt.want)
			}
		})
	}
}

// MarshalYAML (heimdall print) keeps the pool settings and hides the password.
func TestDatabaseMarshalYAML(t *testing.T) {
	d := &Database{ConnectionString: `postgres://heimdall:s3cret@db:5432/heimdall`, MaxOpenConns: 7, MaxIdleConns: 3}
	out, err := yaml.Marshal(d)
	if err != nil {
		t.Fatalf("yaml.Marshal: %v", err)
	}
	for _, want := range []string{`heimdall:REDACTED@db:5432`, `max_open_conns: 7`, `max_idle_conns: 3`} {
		if !strings.Contains(string(out), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(string(out), `s3cret`) {
		t.Errorf("output contains the password:\n%s", out)
	}
}
