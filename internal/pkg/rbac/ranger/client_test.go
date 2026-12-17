package ranger

import (
	"testing"
	"time"
)

// A hung Ranger must not block the sync, or startup, which runs the first sync.
func TestNewClientHasTimeout(t *testing.T) {

	c := NewClient(`svc`, `http://ranger.invalid`, `test-user`, `test-pass`).(*client)
	if c.client.Timeout != 30*time.Second {
		t.Errorf("request timeout %v, want 30s", c.client.Timeout)
	}

}
