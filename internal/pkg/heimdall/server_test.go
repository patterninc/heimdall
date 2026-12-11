package heimdall

import (
	"strings"
	"testing"
)

// `server:` sets where and how heimdall serves the API. Without it, or with nothing under it, the
// defaults apply; a key it sets replaces only that default. `addr`, its old name, fails with the fix.
func TestValidateServer(t *testing.T) {
	tests := []struct {
		name        string
		config      string
		wantAddress string // when valid
		wantErr     string // empty: valid
	}{
		{`no section`, ``, `0.0.0.0:9090`, ``},
		{`empty section`, "server:\n", `0.0.0.0:9090`, ``},
		{`empty mapping`, "server: {}\n", `0.0.0.0:9090`, ``},
		{`address`, "server:\n  address: 127.0.0.1:9191\n", `127.0.0.1:9191`, ``},
		{`old key`, "server:\n  addr: 127.0.0.1:9191\n", ``, `server.addr is now server.address`},
		{`unknown key`, "server:\n  port: 9090\n", ``, `field port not found`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, err := loadAndValidate(t, tt.config)
			if tt.wantErr != `` {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("got %v, want an error containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("validate: %v", err)
			}
			if h.Server.Address != tt.wantAddress {
				t.Errorf("address = %q, want %q", h.Server.Address, tt.wantAddress)
			}
			if h.Server.ReadTimeout != defaultReadTimeout || h.Server.MaxRequestBytes != defaultMaxRequestBytes {
				t.Errorf("read_timeout = %d, max_request_bytes = %d, want the defaults %d and %d",
					h.Server.ReadTimeout, h.Server.MaxRequestBytes, defaultReadTimeout, defaultMaxRequestBytes)
			}
		})
	}
}
