package job

import (
	"testing"

	"github.com/patterninc/heimdall/pkg/object/job/status"
)

func TestInitIssuesIDAndDefaultsStatus(t *testing.T) {
	j := &Job{}
	j.ID, j.Name, j.Version = `client-chosen`, `j`, `0.0.1`
	if err := j.Init(); err != nil {
		t.Fatalf("Init: %v", err)
	}
	if j.ID == `client-chosen` || j.ID == `` {
		t.Errorf("id = %q, want a server-issued id", j.ID)
	}
	if j.Status != status.New {
		t.Errorf("status = %v, want New", j.Status)
	}

	other := &Job{}
	other.Name = `j`
	if err := other.Init(); err != nil {
		t.Fatalf("Init: %v", err)
	}
	if other.ID == j.ID {
		t.Errorf("two jobs got the same id %q", j.ID)
	}
}
