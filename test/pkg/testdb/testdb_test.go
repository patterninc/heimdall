package testdb

import (
	"database/sql"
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

// Each test binary works in a schema of its own, with heimdall deployed in it, so packages running
// at the same time never see each other's rows.
func TestDSNUsesOwnSchema(t *testing.T) {
	db, err := sql.Open(`postgres`, DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var schema string
	var tables int
	if err := db.QueryRow(`select current_schema(), count(*) from information_schema.tables where table_schema = current_schema()`).Scan(&schema, &tables); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(deployed, `search_path=`+schema) || schema == `public` {
		t.Errorf("current schema %q, want this binary's own", schema)
	}
	if tables == 0 {
		t.Errorf("schema %s has no tables, want heimdall deployed", schema)
	}
}
