package janitor

import (
	"reflect"
	"testing"
	"time"
)

// New returns the documented defaults, so a config without a janitor section gets them.
func TestNewHasDefaults(t *testing.T) {
	got := New()
	want := Janitor{
		Keepalive:       defaultKeepalive,
		StaleJob:        defaultStaleJob,
		AWOLTimeout:     defaultAWOLTimeout,
		CleanInterval:   defaultCleanInterval,
		CleanupTimeout:  defaultCleanupTimeout,
		CleanupAttempts: defaultCleanupAttempts,
	}
	if !reflect.DeepEqual(*got, want) {
		t.Errorf("New() = %+v, want %+v", *got, want)
	}
}

// Agents heartbeat jobs every keepalive seconds, or at the default when it isn't set.
func TestKeepaliveInterval(t *testing.T) {
	tests := []struct {
		name      string
		keepalive int
		want      time.Duration
	}{
		{`configured`, 7, 7 * time.Second},
		{`not set`, 0, defaultKeepalive * time.Second},
		{`negative`, -1, defaultKeepalive * time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			j := &Janitor{Keepalive: tt.keepalive}
			if got := j.KeepaliveInterval(); got != tt.want {
				t.Errorf("KeepaliveInterval() = %v, want %v", got, tt.want)
			}
		})
	}
}

// The janitor calls Cleanup cleanup_attempts times, or the default when it isn't set.
func TestCleanupAttempts(t *testing.T) {
	tests := []struct {
		name     string
		attempts int
		want     int
	}{
		{`configured`, 5, 5},
		{`not set`, 0, defaultCleanupAttempts},
		{`negative`, -1, defaultCleanupAttempts},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			j := &Janitor{CleanupAttempts: tt.attempts}
			if got := j.cleanupAttempts(); got != tt.want {
				t.Errorf("cleanupAttempts() = %d, want %d", got, tt.want)
			}
		})
	}
}
