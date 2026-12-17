package clickhouse

import "testing"

func TestDummyRowsAreEmpty(t *testing.T) {
	rows := dummyRows()
	if rows.HasData() {
		t.Error("HasData() = true, want false")
	}
	if rows.Next() {
		t.Error("Next() = true, want false")
	}
}
