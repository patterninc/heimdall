package plugin

import (
	"context"

	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/command"
	"github.com/patterninc/heimdall/pkg/object/job"
)

// Candidate is a command, and a cluster it can run on, that a job's criteria match: both active,
// the cluster has the command's cluster_tags, and the job's criteria match both.
type Candidate struct {
	Command *command.Command
	Cluster *cluster.Cluster
}

// Picker picks where a job runs when more than one candidate matches. It's what a selector
// plugin implements.
type Picker interface {
	// Select returns the index in candidates of the one the job runs on. Heimdall calls it only
	// when there are two or more, sorted by command ID, then cluster ID, so the same set always
	// comes in the same order. ctx carries a deadline: a selector that does I/O must honour it.
	//
	// An error, or an index out of range, fails the job's submission: heimdall doesn't fall back
	// to another choice, so a broken selector is seen, not hidden.
	Select(ctx context.Context, j *job.Job, candidates []*Candidate) (int, error)
}

// SelectorPlugin registers a selector plugin. newFunc returns a new, unconfigured instance: a
// pointer to a struct with `yaml` tags. Heimdall decodes the `selector:` section's `context:` into
// it and calls Init() if the plugin has one.
//
//	var Plugin = plugin.SelectorPlugin(`random`, func() *Random { return &Random{} })
func SelectorPlugin[T Picker](name string, newFunc func() T) Plugin {
	return newPlugin(KindSelector, name, newFunc)
}

// Selector is the `selector:` config section. Heimdall defaults it to the random selector; Build
// turns it into the plugin it names, and from then on it is that plugin:
// h.Selector.Select(ctx, j, candidates).
//
//	selector:
//	  plugin: random          # or selector.random
type Selector struct {
	Config `yaml:",inline"`
	Picker `yaml:"-" json:"-"` // set by Build
}

// Resolve checks that the plugin the section names exists, is a selector plugin, and that the
// section's context decodes into its settings, without building it: no Init, so no I/O.
func (s *Selector) Resolve(r *Registry) error {
	return s.check(r, KindSelector)
}

// Build builds the plugin the section names, configured with its context.
func (s *Selector) Build(r *Registry) (err error) {
	s.Picker, err = build[Picker](r, KindSelector, s.Config)
	return err
}
