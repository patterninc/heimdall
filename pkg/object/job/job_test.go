package job

import (
	"errors"
	"testing"

	"github.com/babourine/x/pkg/set"

	"github.com/patterninc/heimdall/pkg/object"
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

// ValidateRouting rejects a job without command_criteria or cluster_criteria: an empty set would
// match any command or cluster.
func TestValidateRoutingRequiresCriteria(t *testing.T) {
	criteria := func() *set.Set[string] { return set.New([]string{`type:test`}) }
	tests := []struct {
		name             string
		command, cluster *set.Set[string]
	}{
		{`missing command_criteria`, nil, criteria()},
		{`empty command_criteria`, set.New([]string{}), criteria()},
		{`missing cluster_criteria`, criteria(), nil},
		{`empty cluster_criteria`, criteria(), set.New([]string{})},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			j := &Job{CommandCriteria: tt.command, ClusterCriteria: tt.cluster}
			if err := j.ValidateRouting(); !errors.Is(err, object.ErrRoutingTagsRequired) {
				t.Errorf("got error %v, want %v", err, object.ErrRoutingTagsRequired)
			}
		})
	}

	if err := (&Job{CommandCriteria: criteria(), ClusterCriteria: criteria()}).ValidateRouting(); err != nil {
		t.Errorf("with both criteria: %v", err)
	}
}
