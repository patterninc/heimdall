package heimdall

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/command"
	"github.com/patterninc/heimdall/pkg/object/job"
	"github.com/patterninc/heimdall/pkg/object/status"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// fakeSelector records what it was asked and answers with pick and err.
type fakeSelector struct {
	pick     int
	err      error
	calls    int
	got      []string // the candidates it saw, as command/cluster
	deadline time.Duration
}

func (f *fakeSelector) Select(ctx context.Context, _ *job.Job, candidates []*plugin.Candidate) (int, error) {
	f.calls++
	f.got = nil
	for _, c := range candidates {
		f.got = append(f.got, c.Command.ID+`/`+c.Cluster.ID)
	}
	if d, ok := ctx.Deadline(); ok {
		f.deadline = time.Until(d)
	}
	return f.pick, f.err
}

// selectorHeimdall has commands and clusters all active and all matching each other and the
// criteria `a`, plus an inactive cluster and one that lacks the commands' cluster_tags, which
// must never be candidates.
func selectorHeimdall(t *testing.T, commands, clusters []string, s plugin.Picker) *Heimdall {
	t.Helper()
	h := &Heimdall{Commands: command.Commands{}, Clusters: cluster.Clusters{}}
	for _, id := range commands {
		h.Commands[id] = newCommand(id, status.Active, `alice`, `shell`)
	}
	for _, id := range clusters {
		cl := newCluster(id, status.Active, `alice`)
		cl.Tags = tags(`a`, `b`, `x`)
		h.Clusters[id] = cl
	}
	inactive := newCluster(`inactive`, status.Inactive, `alice`)
	inactive.Tags = tags(`a`, `b`, `x`)
	h.Clusters[`inactive`] = inactive
	h.Clusters[`untagged`] = newCluster(`untagged`, status.Active, `alice`) // no `x`
	h.statuses = newStatusCache(loaderOf(nil, nil), loaderOf(nil, nil))
	if err := h.statuses.refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	h.Selector = &plugin.Selector{Picker: s}
	return h
}

func routedJob() *job.Job {
	return &job.Job{CommandCriteria: tags(`a`), ClusterCriteria: tags(`a`)}
}

// The selector decides only when more than one pair matches: it sees every active matching pair,
// sorted by command then cluster, under a deadline, and its pick is where the job runs.
func TestResolveJobAsksSelector(t *testing.T) {

	t.Run(`one candidate`, func(t *testing.T) {
		s := &fakeSelector{}
		h := selectorHeimdall(t, []string{`c1`}, []string{`k1`}, s)
		cm, cl, err := h.resolveJob(t.Context(), routedJob())
		if err != nil || cm.ID != `c1` || cl.ID != `k1` {
			t.Fatalf("resolveJob = %v, %v, %v; want c1, k1, nil", cm, cl, err)
		}
		if s.calls != 0 {
			t.Errorf("selector called %d times for a single candidate, want 0", s.calls)
		}
	})

	t.Run(`several candidates`, func(t *testing.T) {
		s := &fakeSelector{pick: 2}
		h := selectorHeimdall(t, []string{`c2`, `c1`}, []string{`k2`, `k1`}, s)
		cm, cl, err := h.resolveJob(t.Context(), routedJob())
		if err != nil {
			t.Fatal(err)
		}
		want := []string{`c1/k1`, `c1/k2`, `c2/k1`, `c2/k2`}
		if strings.Join(s.got, ` `) != strings.Join(want, ` `) {
			t.Errorf("selector saw %v, want %v", s.got, want)
		}
		if cm.ID != `c2` || cl.ID != `k1` {
			t.Errorf("job runs on %s/%s, want the selector's pick c2/k1", cm.ID, cl.ID)
		}
		if s.deadline <= 0 || s.deadline > selectTimeout {
			t.Errorf("selector's deadline is %v away, want within %v", s.deadline, selectTimeout)
		}
	})

	t.Run(`no candidates`, func(t *testing.T) {
		h := selectorHeimdall(t, nil, []string{`k1`}, &fakeSelector{})
		if _, _, err := h.resolveJob(t.Context(), routedJob()); !errors.Is(err, ErrCommandClusterPairNotFound) {
			t.Errorf("resolveJob: %v, want ErrCommandClusterPairNotFound", err)
		}
	})

}

// A selector that fails, or answers with an index that isn't a candidate, fails the submission:
// heimdall doesn't pick for it.
func TestResolveJobSelectorFailures(t *testing.T) {

	boom := errors.New(`boom`)
	tests := []struct {
		name string
		s    *fakeSelector
		want error
	}{
		{`error`, &fakeSelector{err: boom}, boom},
		{`negative index`, &fakeSelector{pick: -1}, errSelectorIndex},
		{`index past the end`, &fakeSelector{pick: 2}, errSelectorIndex},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := selectorHeimdall(t, []string{`c1`}, []string{`k1`, `k2`}, tt.s)
			if _, _, err := h.resolveJob(t.Context(), routedJob()); !errors.Is(err, tt.want) {
				t.Errorf("resolveJob: %v, want %v", err, tt.want)
			}
		})
	}

}

// Without a selector section, and with an empty one, heimdall uses the random selector, which is
// always compiled in. A section naming another plugin uses that one, and one naming a plugin that
// doesn't exist stops startup.
func TestSelectorSection(t *testing.T) {

	tests := []struct {
		name    string
		config  string
		wantErr string
	}{
		{`no section`, ``, ``},
		{`empty section`, "selector:\n", ``},
		{`random by name`, "selector:\n  plugin: random\n", ``},
		{`random by ID`, "selector:\n  plugin: selector.random\n", ``},
		{`unknown plugin`, "selector:\n  plugin: nope\n", `selector: `},
		{`not a selector`, "selector:\n  plugin: rbac.prefix\n", `selector: `},
		{`random has no settings`, "selector:\n  plugin: random\n  context:\n    weight: 1\n", `selector: `},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, err := buildConfig(t, tt.config)
			if tt.wantErr != `` {
				if err == nil || !strings.HasPrefix(err.Error(), tt.wantErr) {
					t.Errorf("build: %v, want an error starting %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("build: %v", err)
			}
			if h.Selector == nil || h.Selector.Picker == nil {
				t.Fatal("no selector built")
			}
			if _, err := h.Selector.Select(t.Context(), routedJob(), []*plugin.Candidate{{}, {}}); err != nil {
				t.Errorf("Select: %v", err)
			}
		})
	}

}
