package janitor

import (
	"context"
	"testing"

	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/job"
	jobStatus "github.com/patterninc/heimdall/pkg/object/job/status"
	"github.com/patterninc/heimdall/pkg/plugin"
)

type handler struct{}

func (handler) Execute(context.Context, *plugin.Runtime, *job.Job, *cluster.Cluster) error {
	return nil
}
func (handler) Cleanup(context.Context, string, *cluster.Cluster) error { return nil }

type resumer struct{ handler }

func (resumer) Resume(context.Context, *plugin.Runtime, *job.Job, *cluster.Cluster) error { return nil }

func TestSplitResumable(t *testing.T) {

	j := &Janitor{commandHandlers: map[string]plugin.Handler{
		`plain`:     handler{},
		`resumable`: resumer{},
	}}

	newJob := func(id int64, command string, status jobStatus.Status, awol bool, routine int) *reapJob {
		jb := &reapJob{Job: &job.Job{CommandID: command, Status: status}, awol: awol, routine: routine}
		jb.SystemID = id
		return jb
	}

	rest, resumable := j.splitResumable([]*reapJob{
		newJob(1, `resumable`, jobStatus.Running, false, routineRun),     // released
		newJob(2, `resumable`, jobStatus.Accepted, false, routineRun),    // released, run again from the start
		newJob(3, `resumable`, jobStatus.Canceling, false, routineRun),   // canceled
		newJob(4, `plain`, jobStatus.Running, false, routineRun),         // no Resumer, failed
		newJob(5, `unknown`, jobStatus.Running, false, routineRun),       // command no longer loaded
		newJob(6, `resumable`, jobStatus.Running, true, routineRun),      // past awol_timeout, failed
		newJob(7, `resumable`, jobStatus.Running, false, routineCleanup), // cleanup started, never resumed
	})

	if got := ids(resumable); len(got) != 2 || got[0] != 1 || got[1] != 2 {
		t.Fatalf("resumable: got %v, want jobs 1 and 2", got)
	}
	if got := ids(rest); len(got) != 5 || got[0] != 3 || got[4] != 7 {
		t.Fatalf("rest: got %v, want jobs 3 to 7", got)
	}

}

func ids(jobs []*reapJob) []int64 {
	out := make([]int64, 0, len(jobs))
	for _, jb := range jobs {
		out = append(out, jb.SystemID)
	}
	return out
}
