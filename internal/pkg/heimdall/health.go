package heimdall

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/status"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// ErrHealthCheckDisabled: the client asked for a check the cluster doesn't offer.
var ErrHealthCheckDisabled = fmt.Errorf(`%w: health check is not enabled`, ErrBadRequest)

const (
	healthCheckTimeout     = 30 * time.Second
	healthCheckConcurrency = 10
	healthStatusOK         = `ok`
	healthStatusError      = `error`
	healthStatusUnchecked  = `unchecked`
)

type healthCheckConfig struct {
	TimeoutSeconds int `yaml:"timeout_seconds,omitempty" json:"timeout_seconds,omitempty"`
}

type clusterProbe struct {
	cluster    *cluster.Cluster
	handler    plugin.Handler
	pluginName string
}

type healthCheckResult struct {
	ClusterID   string `json:"cluster_id"`
	ClusterName string `json:"cluster_name"`
	Plugin      string `json:"plugin"`
	Status      string `json:"status"`
	LatencyMs   int64  `json:"latency_ms"`
	Error       string `json:"error,omitempty"`
}

type healthChecksResponse struct {
	Healthy bool                `json:"healthy"`
	Checks  []healthCheckResult `json:"checks"`
}

type clusterHealthRequest struct {
	ID string `json:"id"`
}

// getClustersHealth handles GET /clusters/health — runs health checks for all clusters and returns aggregated result.
// Returns 200 when all probes pass, 503 when any fail.
func (h *Heimdall) getClustersHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), h.HealthCheck.timeout())
	defer cancel()

	probes := h.resolveClusterProbes()
	results := h.runHealthChecks(ctx, probes)

	healthy := true
	for _, res := range results {
		if res.Status == healthStatusError {
			healthy = false
			break
		}
	}

	resp := &healthChecksResponse{Healthy: healthy, Checks: results}
	data, err := json.Marshal(resp)
	if err != nil {
		writeAPIError(w, err, nil)
		return
	}
	w.Header().Set(contentTypeKey, contentTypeJSON)
	if healthy {
		w.WriteHeader(http.StatusOK)
	} else {
		w.WriteHeader(http.StatusServiceUnavailable)
	}
	w.Write(data)
}

// getClusterHealth handles GET /cluster/{id}/health — runs health check for one cluster.
func (h *Heimdall) getClusterHealth(ctx context.Context, req *clusterHealthRequest) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, h.HealthCheck.timeout())
	defer cancel()

	cl, found := h.Clusters[req.ID]
	if !found {
		return nil, fmt.Errorf("%w: %s", ErrUnknownClusterID, req.ID)
	}

	if !cl.HealthCheck {
		return nil, fmt.Errorf("%w: cluster %s", ErrHealthCheckDisabled, req.ID)
	}

	probe := h.resolveProbeForCluster(cl)
	if probe == nil {
		return nil, fmt.Errorf("no active command matched cluster %s", req.ID)
	}

	result := h.checkCluster(ctx, probe)
	healthy := result.Status != healthStatusError

	return &healthChecksResponse{Healthy: healthy, Checks: []healthCheckResult{result}}, nil
}

func (h *Heimdall) resolveProbeForCluster(cl *cluster.Cluster) *clusterProbe {
	if cl.Status != status.Active || !cl.HealthCheck {
		return nil
	}
	for _, cmd := range h.Commands {
		if cmd.Status != status.Active {
			continue
		}
		if cl.Tags.Contains(cmd.ClusterTags) {
			return &clusterProbe{
				cluster:    cl,
				handler:    h.commandHandlers[cmd.ID],
				pluginName: cmd.Plugin,
			}
		}
	}
	return nil
}

func (h *Heimdall) resolveClusterProbes() []*clusterProbe {
	var probes []*clusterProbe
	for _, cl := range h.Clusters {
		if cl.Status != status.Active || !cl.HealthCheck {
			continue
		}
		for _, cmd := range h.Commands {
			if cmd.Status != status.Active {
				continue
			}
			if cl.Tags.Contains(cmd.ClusterTags) {
				probes = append(probes, &clusterProbe{
					cluster:    cl,
					handler:    h.commandHandlers[cmd.ID],
					pluginName: cmd.Plugin,
				})
				break
			}
		}
	}
	return probes
}

func (h *Heimdall) runHealthChecks(ctx context.Context, probes []*clusterProbe) []healthCheckResult {
	results := make([]healthCheckResult, len(probes))
	sem := make(chan struct{}, healthCheckConcurrency)
	var wg sync.WaitGroup
	for i, probe := range probes {
		wg.Add(1)
		go func(i int, probe *clusterProbe) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[i] = h.checkCluster(ctx, probe)
		}(i, probe)
	}
	wg.Wait()
	return results
}

func (h *Heimdall) checkCluster(ctx context.Context, probe *clusterProbe) healthCheckResult {
	start := time.Now()
	res := healthCheckResult{
		ClusterID:   probe.cluster.ID,
		ClusterName: probe.cluster.Name,
		Plugin:      probe.pluginName,
	}

	hc, ok := probe.handler.(plugin.HealthChecker)
	if !ok {
		res.Status = healthStatusUnchecked
		res.LatencyMs = time.Since(start).Milliseconds()
		return res
	}

	err := hc.HealthCheck(ctx, probe.cluster)
	res.LatencyMs = time.Since(start).Milliseconds()
	if err != nil {
		res.Status = healthStatusError
		res.Error = err.Error()
	} else {
		res.Status = healthStatusOK
	}
	return res
}

func (c *healthCheckConfig) timeout() time.Duration {
	if c == nil || c.TimeoutSeconds <= 0 {
		return healthCheckTimeout
	}
	return time.Duration(c.TimeoutSeconds) * time.Second
}
