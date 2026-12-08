package testdb

import (
	"strings"
	"testing"
)

func TestWithSearchPath(t *testing.T) {
	tests := []struct{ in, want string }{
		{`postgres://u:p@h:5433/db?sslmode=disable`, `postgres://u:p@h:5433/db?sslmode=disable&search_path=s1`},
		{`postgres://u:p@h:5433/db`, `postgres://u:p@h:5433/db?search_path=s1`},
		{`host=h dbname=db`, `host=h dbname=db search_path=s1`},
	}
	for _, tt := range tests {
		if got := withSearchPath(tt.in, `s1`); got != tt.want {
			t.Errorf("withSearchPath(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

// Each test binary works in a schema of its own, so packages running at the same time never see
// each other's rows.
func TestOpenUsesOwnSchema(t *testing.T) {
	sess, err := Open(t).NewSession(false)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	row, err := sess.QueryRow(`select current_schema()`)
	if err != nil {
		t.Fatal(err)
	}
	var schema string
	if err := row.Scan(&schema); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(deployed.ConnectionString, `search_path=`+schema) || schema == `public` {
		t.Errorf("current schema %q, want this binary's own", schema)
	}
}
