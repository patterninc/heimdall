package cluster

import (
	"errors"
	"testing"

	"github.com/babourine/x/pkg/set"

	"github.com/patterninc/heimdall/pkg/object"
)

// Init rejects a cluster without tags, so a bad config fails at startup.
func TestInitRequiresRoutingTags(t *testing.T) {
	tests := []struct {
		name string
		tags *set.Set[string]
	}{
		{`missing tags`, nil},
		{`empty tags`, set.New([]string{})},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &Cluster{}
			c.Name, c.Tags = `local-0.0.1`, tt.tags
			if err := c.Init(); !errors.Is(err, object.ErrRoutingTagsRequired) {
				t.Errorf("Init: got error %v, want %v", err, object.ErrRoutingTagsRequired)
			}
		})
	}

	c := &Cluster{}
	c.Name, c.Tags = `local-0.0.1`, set.New([]string{`type:local`})
	if err := c.Init(); err != nil {
		t.Errorf("Init with tags: %v", err)
	}
}
