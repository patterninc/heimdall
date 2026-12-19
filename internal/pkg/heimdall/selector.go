package heimdall

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/command"
	"github.com/patterninc/heimdall/pkg/object/job"
	"github.com/patterninc/heimdall/pkg/plugin"
)

const (
	defaultSelector = `random`
	selectTimeout   = time.Second // a selector runs inside the submit request
)

var (
	errSelectorIndex = errors.New(`selector returned an index out of range`)

	telemetryHeimdallSelectCandidate = telemetryPackage.Method(`heimdallSelectCandidate`)
)

// resolveJob finds the command and cluster job runs on: the active pairs its criteria match, and
// when more than one does, the one the selector picks.
func (h *Heimdall) resolveJob(ctx context.Context, j *job.Job) (*command.Command, *cluster.Cluster, error) {

	candidates := h.candidates(j)

	switch len(candidates) {
	case 0:
		return nil, nil, ErrCommandClusterPairNotFound
	case 1:
		return candidates[0].Command, candidates[0].Cluster, nil
	}

	i, err := h.selectCandidate(ctx, j, candidates)
	if err != nil {
		return nil, nil, err
	}

	return candidates[i].Command, candidates[i].Cluster, nil

}

// candidates returns every active command whose tags contain the job's command criteria, paired
// with every active cluster that has the command's cluster_tags and contains the job's cluster
// criteria. They're sorted by command ID, then cluster ID: the config's maps have no order, and a
// selector should see the same set in the same order every time.
func (h *Heimdall) candidates(j *job.Job) []*plugin.Candidate {

	var candidates []*plugin.Candidate

	if j.CommandCriteria == nil || j.ClusterCriteria == nil {
		return nil
	}

	for _, cm := range h.Commands {
		if !h.commandActive(cm) || !cm.Tags.Contains(j.CommandCriteria) {
			continue
		}
		for _, cl := range h.Clusters {
			if h.clusterActive(cl) && cl.Tags.Contains(cm.ClusterTags) && cl.Tags.Contains(j.ClusterCriteria) {
				candidates = append(candidates, &plugin.Candidate{Command: cm, Cluster: cl})
			}
		}
	}

	slices.SortFunc(candidates, func(a, b *plugin.Candidate) int {
		return cmp.Or(cmp.Compare(a.Command.ID, b.Command.ID), cmp.Compare(a.Cluster.ID, b.Cluster.ID))
	})

	return candidates

}

// selectCandidate asks the selector which of the candidates the job runs on, under a deadline.
func (h *Heimdall) selectCandidate(ctx context.Context, j *job.Job, candidates []*plugin.Candidate) (int, error) {

	defer telemetryHeimdallSelectCandidate.Latency(time.Now())

	ctx, cancel := context.WithTimeout(ctx, selectTimeout)
	defer cancel()

	i, err := h.Selector.Select(ctx, j, candidates)
	if err != nil {
		telemetryHeimdallSelectCandidate.Error(`select`)
		return 0, fmt.Errorf("selector: %w", err)
	}
	if i < 0 || i >= len(candidates) {
		telemetryHeimdallSelectCandidate.Error(`index`)
		return 0, fmt.Errorf("%w: %d of %d candidates", errSelectorIndex, i, len(candidates))
	}

	telemetryHeimdallSelectCandidate.Success()

	return i, nil

}
