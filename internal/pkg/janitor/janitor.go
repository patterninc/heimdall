// Package janitor looks after jobs that no agent is taking care of. It has two duties:
//
//   - Reaping: a job whose agent stopped heartbeating for stale_job seconds is released, with
//     its remote work left running, to another agent if its command plugin can resume it. It is
//     failed otherwise, or once its last heartbeat is awol_timeout old. A CANCELING job that no
//     live agent holds is canceled. Before failing or canceling a job, the janitor calls its
//     command plugin's Cleanup to stop the job's remote work.
//   - Retention: jobs that finished (failed, killed, succeeded or canceled) and haven't changed
//     for finished_job_retention_days are deleted with their tags. Jobs that haven't finished
//     are never deleted. Commands and clusters that have been DELETED (removed from the config)
//     for an hour are deleted once no job refers to them.
//
// Agents heartbeat the jobs they run every keepalive seconds; see Janitor.KeepaliveInterval.
package janitor

import (
	"context"
	"time"

	"github.com/babourine/x/pkg/telemetry"
	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/plugin"
)

const (
	defaultJobLimit = 3

	// deletedGrace is how long a DELETED command or cluster is kept before the janitor may purge
	// it. A replica's status cache can route one more job to it for a few seconds, and a config
	// rollback within the hour revives the same row.
	deletedGrace = time.Hour
)

// Defaults, in seconds.
const (
	defaultKeepalive     = 5    // how often an agent heartbeats a job it runs
	defaultStaleJob      = 45   // a job whose heartbeat is older than this is stale
	defaultAWOLTimeout   = 3600 // a stale job this old is failed rather than released for resuming
	defaultCleanInterval = 60   // how long the janitor sleeps when it finds nothing to do

	// defaultCleanupTimeout bounds one call to the Cleanup method of a job's command plugin: long
	// enough to stop the job's remote work (ECS tasks, for example), short enough that a hung call
	// can't stall the janitor.
	defaultCleanupTimeout = 300

	// defaultCleanupAttempts is how many times the janitor calls a job's Cleanup before it ends the
	// job without it.
	defaultCleanupAttempts = 3
)

var (
	telemetryPackage      = telemetry.NewPackage(`janitor`)
	telemetryJanitorSweep = telemetryPackage.Method(`janitorSweep`)
)

type Janitor struct {
	Keepalive                int    `yaml:"keepalive,omitempty" json:"keepalive,omitempty"`
	StaleJob                 int    `yaml:"stale_job,omitempty" json:"stale_job,omitempty"`
	AWOLTimeout              int    `yaml:"awol_timeout,omitempty" json:"awol_timeout,omitempty"`
	FinishedJobRetentionDays int    `yaml:"finished_job_retention_days,omitempty" json:"finished_job_retention_days,omitempty"`
	CleanInterval            int    `yaml:"clean_interval,omitempty" json:"clean_interval,omitempty"`
	CleanupTimeout           int    `yaml:"cleanup_timeout,omitempty" json:"cleanup_timeout,omitempty"` // seconds per command plugin Cleanup call
	CleanupAttempts          int    `yaml:"cleanup_attempts,omitempty" json:"cleanup_attempts,omitempty"`
	agentName                string // the janitor's claims carry the name of the heimdall agent it runs in
	jobs                     jobStore
	catalogs                 []catalogStore
	commandHandlers          map[string]plugin.Handler
	clusters                 cluster.Clusters
}

// jobStore is what the janitor needs from heimdall's job store: plugin.JobStore has it.
type jobStore interface {
	ClaimForCleanup(ctx context.Context, req plugin.CleanupRequest) (*plugin.CleanupClaims, error)
	HeartbeatCleanup(ctx context.Context, agent string, systemJobIDs []int64) error
	FinalizeCleanup(ctx context.Context, agent string, systemJobIDs []int64) error
	DeleteFinished(ctx context.Context, before time.Time) error
}

// catalogStore is what the janitor needs from heimdall's command and cluster stores:
// plugin.CommandStore and plugin.ClusterStore have it.
type catalogStore interface {
	PurgeDeleted(ctx context.Context, before time.Time) error
}

// New returns a janitor with the default settings; config overrides them.
func New() *Janitor {
	return &Janitor{
		Keepalive:       defaultKeepalive,
		StaleJob:        defaultStaleJob,
		AWOLTimeout:     defaultAWOLTimeout,
		CleanInterval:   defaultCleanInterval,
		CleanupTimeout:  defaultCleanupTimeout,
		CleanupAttempts: defaultCleanupAttempts,
	}
}

// Start runs the janitor in the background. agentName is the heimdall agent's name: the janitor's
// claims on the jobs it cleans up carry it, with the CLEANUP routine type.
func (j *Janitor) Start(jobs jobStore, commands, clusterStore catalogStore, commandHandlers map[string]plugin.Handler, clusters cluster.Clusters, agentName string) error {

	j.agentName = agentName
	j.jobs = jobs
	j.catalogs = []catalogStore{commands, clusterStore}
	j.commandHandlers = commandHandlers
	j.clusters = clusters

	// kick off janitor worker in the background.
	go func() {
		for {
			// if no jobs are found, sleep before checking again
			if !j.sweep() {
				time.Sleep(time.Duration(j.CleanInterval) * time.Second)
			}
		}
	}()

	return nil

}

// sweep runs one janitor pass: finished jobs past retention, deleted catalog entries, then stale
// and canceling jobs. It reports whether the worker found jobs to clean up.
func (j *Janitor) sweep() bool {

	defer telemetryJanitorSweep.Latency(time.Now())

	failed := false
	if err := j.cleanupFinishedJobs(); err != nil {
		telemetryJanitorSweep.Error("cleanup_finished_jobs")
		failed = true
	}
	if err := j.purgeDeletedCatalog(); err != nil {
		telemetryJanitorSweep.Error("purge_deleted_catalog")
		failed = true
	}
	jobsFound := j.worker()

	if !failed {
		telemetryJanitorSweep.Success()
	}

	return jobsFound

}

// KeepaliveInterval is how often an agent heartbeats a job it runs. Zero or less means the default.
func (j *Janitor) KeepaliveInterval() time.Duration {
	seconds := j.Keepalive
	if seconds <= 0 {
		seconds = defaultKeepalive
	}
	return time.Duration(seconds) * time.Second
}

// cleanupTimeout bounds one call to the Cleanup method of a job's command plugin. The janitor calls
// it to stop a job's remote work (ECS tasks, for example); without a deadline, a hung call would
// stall the janitor forever. Zero or less means the default.
func (j *Janitor) cleanupTimeout() time.Duration {
	seconds := j.CleanupTimeout
	if seconds <= 0 {
		seconds = defaultCleanupTimeout
	}
	return time.Duration(seconds) * time.Second
}

// cleanupAttempts is how many times the janitor calls a job's Cleanup before it ends the job
// without it. Zero or less means the default.
func (j *Janitor) cleanupAttempts() int {
	if j.CleanupAttempts <= 0 {
		return defaultCleanupAttempts
	}
	return j.CleanupAttempts
}
