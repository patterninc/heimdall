package janitor

import (
	"context"
	"io"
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

func (resumer) Resume(context.Context, io.Writer, *plugin.Runtime, *job.Job, *cluster.Cluster) error {
	return nil
}

// TestDecide is the janitor's policy for each job the store picks.
func TestDecide(t *testing.T) {

	j := &Janitor{CleanupAttempts: 3, commandHandlers: map[string]plugin.Handler{
		`plain`:     handler{},
		`resumable`: resumer{},
	}}

	tests := []struct {
		name     string
		command  string
		status   jobStatus.Status
		cleaning bool
		attempts int
		awol     bool
		want     plugin.CleanupDecision
	}{
		{`running resumable job is released`, `resumable`, jobStatus.Running, false, 0, false, plugin.Release},
		{`accepted resumable job is released, to run again from the start`, `resumable`, jobStatus.Accepted, false, 0, false, plugin.Release},
		{`canceling resumable job is claimed`, `resumable`, jobStatus.Canceling, false, 0, false, plugin.Claim},
		{`job without a Resumer is claimed`, `plain`, jobStatus.Running, false, 0, false, plugin.Claim},
		{`job whose command is no longer loaded is claimed`, `unknown`, jobStatus.Running, false, 0, false, plugin.Claim},
		{`resumable job past awol_timeout is claimed`, `resumable`, jobStatus.Running, false, 0, true, plugin.Claim},
		{`resumable job in cleanup is claimed, never resumed`, `resumable`, jobStatus.Running, true, 1, false, plugin.Claim},
		{`job with attempts left is claimed again`, `plain`, jobStatus.Running, true, 2, false, plugin.Claim},
		{`job out of attempts is ended`, `plain`, jobStatus.Running, true, 3, false, plugin.End},
		{`canceling job out of attempts is ended`, `plain`, jobStatus.Canceling, true, 3, false, plugin.End},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := plugin.CleanupCandidate{Job: &job.Job{CommandID: tt.command, Status: tt.status}, Cleaning: tt.cleaning, Attempts: tt.attempts, AWOL: tt.awol}
			if got := j.decide(c); got != tt.want {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}

}
