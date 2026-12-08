package cluster

import (
	"context"
	"fmt"

	"github.com/patterninc/heimdall/pkg/object"
	"github.com/patterninc/heimdall/pkg/object/job"
	"github.com/patterninc/heimdall/pkg/object/status"
)

var (
	ErrClusterIDsAreNotUnique = fmt.Errorf(`cluster IDs are not unique`)
)

// AccessChecker is one of the cluster's rbacs, built: it decides whether a user's query may run on
// the cluster. It's plugin.AccessChecker, declared here because package plugin imports this one.
type AccessChecker interface {
	HasAccess(ctx context.Context, user, query string) (bool, error)
}

type Cluster struct {
	object.Object `yaml:",inline" json:",inline"`
	Status        status.Status            `yaml:"status,omitempty" json:"status,omitempty"`
	HealthCheck   bool                     `yaml:"health_check,omitempty" json:"health_check,omitempty"`
	RBACNames     []string                 `yaml:"rbacs,omitempty" json:"rbacs,omitempty"`
	RBACs         []AccessChecker          `yaml:"-" json:"-"` // set at build, from RBACNames
	Attributes    map[string]job.Attribute `yaml:"attributes,omitempty" json:"attributes,omitempty"`
}

type Clusters map[string]*Cluster

func (c *Clusters) UnmarshalYAML(unmarshal func(interface{}) error) error {

	var temp []*Cluster

	if err := unmarshal(&temp); err != nil {
		return err
	}

	items := make(map[string]*Cluster)

	for _, t := range temp {
		if t.ID == `` {
			t.ID = t.Name
		}
		items[t.ID] = t
	}

	if len(temp) != len(items) {
		return ErrClusterIDsAreNotUnique
	}

	*c = items

	return nil

}

// ValidateRouting checks that the cluster has tags. Call it before Init adds the
// _id/_name/_version tags, or it can't tell whether any were given.
func (c *Cluster) ValidateRouting() error {
	return object.RequireTags(`tags`, c.Tags)
}

func (c *Cluster) Init() error {

	if err := c.ValidateRouting(); err != nil {
		return err
	}

	if err := c.Object.Init(); err != nil {
		return err
	}

	if c.Status == 0 {
		c.Status = status.Active
	}

	return nil

}
