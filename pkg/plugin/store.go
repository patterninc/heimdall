package plugin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"gopkg.in/yaml.v3"

	heimdallContext "github.com/patterninc/heimdall/pkg/context"

	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/command"
	"github.com/patterninc/heimdall/pkg/object/job"
	jobStatus "github.com/patterninc/heimdall/pkg/object/job/status"
	"github.com/patterninc/heimdall/pkg/object/status"
)

// Store errors. A store returns them, wrapped or not, so heimdall can tell the API's caller what
// went wrong; any other error is the store's own failure.
var (
	// ErrNotFound: the command, cluster or job doesn't exist.
	ErrNotFound = errors.New(`not found`)
	// ErrDeleted: the command or cluster is DELETED, because it's no longer in the config. Only the
	// config can bring it back, so its status can't be changed.
	ErrDeleted = errors.New(`deleted`)
	// ErrInvalidCursor: a JobsQuery cursor the store didn't issue, or can't read.
	ErrInvalidCursor = errors.New(`invalid pagination cursor`)
	// ErrJobNotRunnable: SetRunning found the job canceled or already ended, so the agent mustn't
	// run it.
	ErrJobNotRunnable = errors.New(`job is canceled or has ended`)
	// ErrLeaseLost: SetRunning or Finish found that the agent no longer holds the job: a janitor
	// took it for cleanup, or released it to another agent. The job is its new holder's.
	ErrLeaseLost = errors.New(`agent no longer holds the job`)
)

// Limits every store keeps to, so clients see the same behaviour whatever the store.
const (
	// MaxJobErrorLength is the most characters of a job's error a store keeps: Insert and Finish
	// cut a longer one to this length rather than fail.
	MaxJobErrorLength = 1024
	// MaxJobsPage is the most jobs JobStore.List returns in one page, and the page size when the
	// query asks for none.
	MaxJobsPage = 101
)

// Storer is everything heimdall keeps: what a store plugin implements. It hands out one store per
// kind of object heimdall has: commands, clusters and jobs.
//
// Each store method is one atomic operation: it either happens completely or not at all, and how
// the store gets there (a transaction, a conditional write) is its own business. No method waits on
// anything outside the store while it holds a lock. Every method takes the caller's context: a
// store stops waiting when the context is done.
type Storer interface {
	Commands() CommandStore
	Clusters() ClusterStore
	Jobs() JobStore
}

// SQLStore is a store on a SQL database that lets plugins run their own queries on it, through
// database/sql: an api plugin's health check, or tables of its own.
type SQLStore interface {
	// DB returns the store's connection pool. It opens no connection: the pool connects on use.
	DB() (*sql.DB, error)
}

// ErrNotSQLStore: the build's store doesn't run on a SQL database, so it has no DB.
var ErrNotSQLStore = errors.New(`the store is not a SQL store`)

// Deployer is a store that can deploy a database schema, from a list file naming the scripts to
// run in order. deploydb uses it; heimdall never deploys, so it isn't part of Storer.
type Deployer interface {
	Deploy(ctx context.Context, listFile string) error
}

// Store is the `store:` config section, and once built, the store heimdall uses, one field per
// kind of object: h.Store.Jobs.Insert(ctx, j).
//
// The section holds the store's settings directly; the build decides which store they configure,
// because a build registers exactly one store plugin:
//
//	store:
//	  connection_string: postgres://heimdall@db:5432/heimdall
type Store struct {
	Commands CommandStore `yaml:"-" json:"-"` // set by Build
	Clusters ClusterStore `yaml:"-" json:"-"`
	Jobs     JobStore     `yaml:"-" json:"-"`

	settings *heimdallContext.Context
	built    Storer // set by Build
	id       string // the built plugin's ID
}

// NewStore returns the stores st hands out.
func NewStore(st Storer) *Store {
	s := &Store{built: st}
	s.use(st)
	return s
}

func (s *Store) use(st Storer) {
	s.Commands, s.Clusters, s.Jobs = st.Commands(), st.Clusters(), st.Jobs()
}

// UnmarshalYAML keeps the section's settings for the store plugin: which plugin that is isn't
// known until the registry is.
func (s *Store) UnmarshalYAML(node *yaml.Node) error {
	settings := heimdallContext.Context{}
	if err := node.Decode(&settings); err != nil {
		return err
	}
	s.settings = &settings
	return nil
}

// MarshalYAML prints the settings with secrets redacted: sensitive keys, and passwords inside
// connection strings.
func (s Store) MarshalYAML() (any, error) {
	return s.redacted(), nil
}

// MarshalJSON prints the settings the same way.
func (s Store) MarshalJSON() ([]byte, error) {
	return json.Marshal(s.redacted())
}

// Resolve finds the build's store plugin and checks that the settings decode into it, without
// building it: no Init, so no I/O.
func (s *Store) Resolve(r *Registry) error {
	p, err := r.only(KindStore)
	if err != nil {
		return err
	}
	if err := p.decode(s.settings); err != nil {
		return fmt.Errorf("plugin %s: %w", p.ID(), err)
	}
	return nil
}

// Build builds the build's store plugin, configured with the settings, and uses its stores.
func (s *Store) Build(r *Registry) error {
	p, err := r.only(KindStore)
	if err != nil {
		return err
	}
	v, err := p.build(s.settings)
	if err != nil {
		return fmt.Errorf("plugin %s: %w", p.ID(), err)
	}
	// StorePlugin only accepts newFuncs that return a Storer
	s.built, s.id = v.(Storer), p.ID()
	s.use(s.built)
	return nil
}

// DB returns the connection pool of the built store, which must be a SQLStore.
func (s *Store) DB() (*sql.DB, error) {
	q, ok := s.built.(SQLStore)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrNotSQLStore, s.id)
	}
	return q.DB()
}

// Deploy deploys the scripts listFile names with the built store, which must be a Deployer.
func (s *Store) Deploy(ctx context.Context, listFile string) error {
	d, ok := s.built.(Deployer)
	if !ok {
		return fmt.Errorf("store plugin %s can't deploy a schema", s.id)
	}
	return d.Deploy(ctx, listFile)
}

// CatalogStore keeps one kind of catalog object: commands or clusters. The config owns their
// definitions and the store owns their status: heimdall reconciles the store with its config at
// startup, routing reads the statuses, and the API reads the objects and changes their status.
// Commands and clusters are kept the same way, so they share this interface.
type CatalogStore[T any] interface {
	// Reconcile makes the store match the config, as one atomic operation:
	//   - every configured object's definition and tags (and a command's cluster tags) are recorded;
	//   - a new object gets its configured status, and so does a DELETED one that's back in the
	//     config; any other object keeps the status it has, so a restart doesn't undo the API's;
	//   - a stored object that isn't configured becomes DELETED if it's INACTIVE and has no jobs on
	//     the queue; otherwise it's left as it is.
	// Replicas may reconcile at the same time, so it must not deadlock with itself.
	Reconcile(ctx context.Context, configured []T) error
	// Statuses returns the status of every stored object, DELETED ones included, by ID.
	Statuses(ctx context.Context) (map[string]status.Status, error)
	// Get returns an object by ID, with its context and tags, or ErrNotFound.
	Get(ctx context.Context, id string) (T, error)
	// GetStatus returns only an object's Status and UpdatedAt, or ErrNotFound.
	GetStatus(ctx context.Context, id string) (T, error)
	// SetStatus sets an object's status, recording who set it. It returns ErrNotFound for an
	// unknown object and ErrDeleted for a DELETED one, which only Reconcile changes.
	SetStatus(ctx context.Context, id string, s status.Status, user string) error
	// List returns every object that matches q, newest first, with their context and tags. It
	// never pages: the catalog comes from the config, so it stays small.
	List(ctx context.Context, q CatalogQuery) ([]T, error)
	// PurgeDeleted deletes, with their tags, the DELETED objects that became DELETED before
	// `before` and that no job refers to. Jobs that ran on an object keep it, so their history
	// still names it. Janitors on several replicas may purge at the same time.
	PurgeDeleted(ctx context.Context, before time.Time) error
}

type (
	CommandStore = CatalogStore[*command.Command]
	ClusterStore = CatalogStore[*cluster.Cluster]
)

// JobStore keeps jobs: what was asked for, where it ran, and how it ended. It also queues async jobs
// for agents, and hands the janitor the jobs to reap.
//
// Queue: an async job is claimed by one agent at a time; the agent keeps its claim alive with
// Keepalive while it runs the job. Reaping: the janitor claims jobs whose agent went quiet, and jobs
// canceled while queued or running, runs their plugin's Cleanup with no lock held, then finalizes
// the ones it still holds.
type JobStore interface {
	// Insert records a job that runs the command and cluster with these IDs, with its tags and
	// criteria, and sets j.SystemID. An async job (!j.IsSync) is also queued for an agent to claim.
	// A sync job is never queued, so Insert refuses one that hasn't ended and stores nothing.
	// j.Error is cut to MaxJobErrorLength characters.
	//
	// An async job is queued only for an active command and cluster, as of the moment it's stored: a
	// status change under way that commits first counts. Otherwise Insert returns ErrNotFound and
	// stores nothing. A sync job has already run, so it's recorded whatever their status.
	Insert(ctx context.Context, j *job.Job, commandID, clusterID string) error
	// Get returns a job by ID, with its context, tags, criteria and attributes, or ErrNotFound.
	Get(ctx context.Context, id string) (*job.Job, error)
	// GetStatus returns only a job's Status, Error, UpdatedAt and User, or ErrNotFound.
	GetStatus(ctx context.Context, id string) (*job.Job, error)
	// List returns one page of the jobs that match q.
	List(ctx context.Context, q JobsQuery) (*JobsPage, error)
	// Cancel moves a job that hasn't finished to CANCELING, recording who canceled it. It returns
	// false when there's nothing to cancel: the job doesn't exist, or it has finished.
	Cancel(ctx context.Context, id, user string) (bool, error)

	// Claim claims up to limit queued jobs that no agent holds and that aren't CANCELING, oldest
	// first, for the agent. Claimed jobs that aren't RUNNING move to ACCEPTED; a RUNNING job is one
	// the janitor released for another agent to resume. Jobs come with their context, tags and
	// criteria.
	Claim(ctx context.Context, agent string, limit int) ([]*job.Job, error)
	// SetRunning moves a job the agent claimed to RUNNING and records j.JobAttributes. It acts only
	// while the agent still holds its run claim, checked in the same step. Otherwise it changes
	// nothing and returns ErrJobNotRunnable for a job that is no longer ACCEPTED or RUNNING
	// (canceled, or ended by the janitor since it was claimed), or ErrLeaseLost for one another
	// holder now has: the agent must not run it.
	SetRunning(ctx context.Context, agent string, j *job.Job) error
	// Finish records j.Status, j.Error and j.JobAttributes for the agent that runs the job. A final
	// status removes the job from the queue; CANCELING keeps it there, released, for the janitor
	// to clean up and end. Any other status is an error and changes nothing: a job that isn't
	// final never leaves the queue. Finish acts only while the agent still holds its run claim,
	// checked in the same step that gives the claim up; otherwise it changes nothing and returns
	// ErrLeaseLost, since the janitor or another agent now owns the job's outcome. j.Error is cut
	// to MaxJobErrorLength characters.
	Finish(ctx context.Context, agent string, j *job.Job) error
	// Keepalive refreshes the agent's claim on a job it runs. It never touches a claim the agent
	// doesn't hold, including the janitor's claim under the same agent name.
	Keepalive(ctx context.Context, systemJobID int64, agent string) error

	// ClaimForCleanup picks up to req.Limit jobs to reap and acts on each as req.Decide says, in
	// one atomic step per batch. It skips a job that someone else claimed between being picked and
	// being claimed. The pick locks each picked job, as storetest's LockJob does. It may also lock
	// the queue entry of a job whose holder went quiet, so the pick sees its latest heartbeat, but
	// never the entry of a CANCELING job that no agent holds and that isn't AWOL.
	ClaimForCleanup(ctx context.Context, req CleanupRequest) (*CleanupClaims, error)
	// HeartbeatCleanup refreshes the agent's cleanup claims on these jobs. A claim another janitor
	// has taken over is left alone.
	HeartbeatCleanup(ctx context.Context, agent string, systemJobIDs []int64) error
	// FinalizeCleanup ends the jobs whose cleanup claim the agent still holds: a CANCELING job
	// becomes CANCELED, any other unfinished job FAILED, and the job leaves the queue. A job the
	// agent no longer holds is left alone, and a job leaves the queue only once it's final.
	FinalizeCleanup(ctx context.Context, agent string, systemJobIDs []int64) error
	// DeleteFinished deletes finished jobs last updated before the cutoff, with their tags.
	DeleteFinished(ctx context.Context, before time.Time) error
}

// CatalogQuery filters a list of commands or clusters. Pattern fields match the way SQL `like`
// does: `%` matches any run of characters and `_` any one; an empty field matches everything.
// Fields of one query must all match.
type CatalogQuery struct {
	ID, Name, Version, User string
	Plugin                  string // commands only
	Statuses                []status.Status
}

// JobsQuery filters, sorts and pages a list of jobs. Pattern fields match as in CatalogQuery.
type JobsQuery struct {
	ID, Name, Version, User string
	Command, Cluster        string // patterns on the command's and cluster's names
	Statuses                []jobStatus.Status
	Tags                    []string // the job must have every one

	OrderBy   JobsOrder
	Ascending bool   // newest first when false
	Cursor    string // JobsPage.Next of the previous page; empty for the first page
	Limit     int    // the page size: at most MaxJobsPage, and MaxJobsPage when zero or less
}

// JobsOrder is the field a job list is sorted by. Jobs that tie are ordered by when they were
// submitted, so a page boundary never drops or repeats a job.
type JobsOrder string

const (
	OrderBySubmitted JobsOrder = ``
	OrderByID        JobsOrder = `id`
	OrderByCreated   JobsOrder = `created_at`
	OrderByUpdated   JobsOrder = `updated_at`
)

// JobsPage is one page of a job list. Next is the cursor for the page after it, empty on the last.
type JobsPage struct {
	Jobs []*job.Job
	Next string
}

// CleanupRequest is one batch of the janitor's work: see JobStore.ClaimForCleanup.
type CleanupRequest struct {
	Agent string // the janitor's name: its claims carry it
	Limit int    // jobs to pick, at most

	// StaleAfter: a claim whose last heartbeat is older is stale. AWOLAfter: a queued job whose
	// agent has been quiet this long can no longer be resumed.
	StaleAfter, AWOLAfter time.Duration

	// Decide says what to do with each picked job. It runs while the store holds the batch, so
	// it must return at once: no I/O, no waiting.
	Decide func(CleanupCandidate) CleanupDecision
}

// CleanupCandidate is a job the janitor may reap, as the store found it.
type CleanupCandidate struct {
	Job *job.Job // SystemID, ID, Status, CommandID, CommandName, ClusterID and ClusterName are set

	// Cleaning: a janitor already holds the job for cleanup, and Attempts is how many cleanups
	// have been tried. Otherwise an agent was running the job, or it was never claimed.
	Cleaning bool
	Attempts int
	AWOL     bool // stale for longer than AWOLAfter
}

// CleanupDecision is what the janitor does with a candidate.
type CleanupDecision int

const (
	// Claim the job for cleanup: the store counts one more attempt (the first, if the job wasn't
	// Cleaning) and returns it in CleanupClaims.Claimed.
	Claim CleanupDecision = iota
	// Release the job back to the queue, for another agent to resume.
	Release
	// End the job without cleanup, as JobStore.FinalizeCleanup would, and return it in
	// CleanupClaims.Ended.
	End
)

// CleanupClaims is the outcome of one JobStore.ClaimForCleanup.
type CleanupClaims struct {
	Found   bool       // whether any job was picked, whatever was decided for it
	Claimed []*job.Job // now held by the agent, for cleanup
	Ended   []*job.Job // ended without cleanup
}

// StorePlugin registers a store plugin. newFunc returns a new, unconfigured instance: a pointer to
// a struct with `yaml` tags. Heimdall decodes the store's settings into it and calls Init() if the
// plugin has one.
//
//	var Plugin = plugin.StorePlugin(`postgres`, func() *Store { return &Store{} })
func StorePlugin[T Storer](name string, newFunc func() T) Plugin {
	return newPlugin(KindStore, name, newFunc)
}
