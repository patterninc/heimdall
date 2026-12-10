package command

import (
	"testing"

	"github.com/babourine/x/pkg/set"
)

func newCommand(t *testing.T, patterns ...string) *Command {
	t.Helper()
	c := &Command{}
	c.Name = `cmd-0.0.1`
	if patterns != nil {
		c.AllowedCallers = set.New(patterns)
	}
	if err := c.Init(); err != nil {
		t.Fatalf("Init: %v", err)
	}
	return c
}

func TestIsCallerAllowed(t *testing.T) {
	tests := []struct {
		name     string
		patterns []string
		allowed  []string
		denied   []string
	}{
		{
			name:    `no patterns allows anyone`,
			allowed: []string{`alice@corp.com`, `anyone`, ``},
		},
		{
			name:     `exact`,
			patterns: []string{`alice@corp\.com`},
			allowed:  []string{`alice@corp.com`},
			denied:   []string{`bob@corp.com`, `alice@corpXcom`, ``},
		},
		{
			name:     `regex`,
			patterns: []string{`[a-z]+@corp\.com`},
			allowed:  []string{`alice@corp.com`, `bob@corp.com`},
			denied:   []string{`Alice@corp.com`, `alice@other.com`},
		},
		{
			name:     `anchored at both ends`,
			patterns: []string{`alice@corp\.com`},
			denied:   []string{`alice@corp.com.evil`, `evil.alice@corp.com`, "alice@corp.com\n"},
		},
		{
			name:     `alternation inside a pattern stays anchored`,
			patterns: []string{`alice|bob`},
			allowed:  []string{`alice`, `bob`},
			denied:   []string{`alice-admin`, `not-bob`},
		},
		{
			name:     `several patterns are OR'd`,
			patterns: []string{`alice`, `svc-.*`},
			allowed:  []string{`alice`, `svc-etl`},
			denied:   []string{`bob`},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newCommand(t, tt.patterns...)
			for _, user := range tt.allowed {
				if !c.IsCallerAllowed(user) {
					t.Errorf("IsCallerAllowed(%q) = false, want true", user)
				}
			}
			for _, user := range tt.denied {
				if c.IsCallerAllowed(user) {
					t.Errorf("IsCallerAllowed(%q) = true, want false", user)
				}
			}
		})
	}
}

func TestInitRejectsBadPatterns(t *testing.T) {
	for name, pattern := range map[string]string{`empty`: ``, `blank`: `   `, `invalid regex`: `alice(`} {
		t.Run(name, func(t *testing.T) {
			c := &Command{AllowedCallers: set.New([]string{`ok`, pattern})}
			c.Name = `cmd-0.0.1`
			if err := c.Init(); err == nil {
				t.Errorf("Init with allowed_callers %q: no error", pattern)
			}
		})
	}
}
