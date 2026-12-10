package heimdall

import (
	"context"
	"time"
)

var (
	telemetryHeimdallJobKeepalive = telemetryPackage.Method(`heimdallJobKeepalive`)
)

// jobKeepalive refreshes the agent's claim on a job every keepalive interval until done closes.
func (h *Heimdall) jobKeepalive(done <-chan struct{}, jobID int64, agentName string) {

	interval := h.Janitor.KeepaliveInterval()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	// Track DB connection for job keepalive
	defer telemetryHeimdallJobKeepalive.Latency(time.Now())

	for {
		select {
		case <-ticker.C:
			// make the best effort to keep the job "alive" (eat the error!); a tick that can't
			// finish before the next one gives up
			ctx, cancel := context.WithTimeout(context.Background(), interval)
			h.Store.Jobs.Keepalive(ctx, jobID, agentName)
			cancel()
		case _, stillOpen := <-done:
			if !stillOpen {
				telemetryHeimdallJobKeepalive.Success()

				return
			}
		}
	}

}
