package object

import (
	"testing"

	"github.com/babourine/x/pkg/set"
)

func TestInit(t *testing.T) {
	tests := []struct {
		name     string
		in       Object
		wantID   string
		wantUser string
		wantTags []string
	}{
		{
			name:     `defaults`,
			in:       Object{Name: `ping`, Version: `0.0.1`},
			wantID:   `ping`,
			wantUser: defaultUser,
			wantTags: []string{`_id:ping`, `_name:ping`, `_version:0.0.1`},
		},
		{
			name:     `explicit id and user kept`,
			in:       Object{ID: `ping-0.0.1`, Name: `ping`, Version: `0.0.1`, User: `alice`},
			wantID:   `ping-0.0.1`,
			wantUser: `alice`,
			wantTags: []string{`_id:ping-0.0.1`, `_name:ping`, `_version:0.0.1`},
		},
		{
			name:     `existing tags kept`,
			in:       Object{Name: `ping`, Version: `0.0.1`, Tags: set.New([]string{`type:ping`})},
			wantID:   `ping`,
			wantUser: defaultUser,
			wantTags: []string{`type:ping`, `_id:ping`, `_name:ping`, `_version:0.0.1`},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o := tt.in
			if err := o.Init(); err != nil {
				t.Fatalf("Init: %v", err)
			}
			if o.ID != tt.wantID || o.User != tt.wantUser {
				t.Errorf("id, user = %q, %q, want %q, %q", o.ID, o.User, tt.wantID, tt.wantUser)
			}
			if o.Tags.Len() != len(tt.wantTags) || !o.Tags.Contains(set.New(tt.wantTags)) {
				t.Errorf("tags = %v, want %v", o.Tags.Slice(), tt.wantTags)
			}
		})
	}
}
