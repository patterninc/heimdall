package heimdall

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/babourine/x/pkg/build"
	"github.com/babourine/x/pkg/config"
	"github.com/babourine/x/pkg/telemetry"
	"gopkg.in/yaml.v3"

	"github.com/patterninc/heimdall/internal/pkg/janitor"
	"github.com/patterninc/heimdall/internal/pkg/pool"
	"github.com/patterninc/heimdall/internal/pkg/selector/random"
	"github.com/patterninc/heimdall/internal/pkg/server"
	heimdallContext "github.com/patterninc/heimdall/pkg/context"
	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/command"
	"github.com/patterninc/heimdall/pkg/object/job"
	"github.com/patterninc/heimdall/pkg/plugin"
)

var (
	errStoreRequired      = errors.New(`store: is required`)
	errRBACNamesNotUnique = errors.New(`rbac names are not unique`)
)

var (
	telemetryPackage = telemetry.NewPackage(`heimdall`)
)

const (
	defaultJobsDirectory     = `/tmp/heimdall`
	defaultArchiveDirectory  = defaultJobsDirectory + `/archive`
	defaultResultDirectory   = defaultJobsDirectory + `/result`
	callerUserHeader         = `X-Heimdall-User`
	callerGroupsHeader       = `X-Heimdall-Groups`
	versionHeader            = `X-Heimdall-Version`
	defaultAddress           = `0.0.0.0:9090`
	defaultReadTimeout       = 15 // seconds
	defaultWriteTimeout      = 15 // seconds
	defaultIdleTimeout       = 30 // seconds
	defaultReadHeaderTimeout = 2  // seconds
	defaultShutdownTimeout   = 30 // seconds
	shutdownTimeoutEnvVar    = `HEIMDALL_SHUTDOWN_TIMEOUT`

	// API request bodies above this get 413; heimdall's largest expected body is ~100 KiB
	defaultMaxRequestBytes = 1 << 20
)

type Heimdall struct {
	Server               *server.Server       `yaml:"server,omitempty" json:"server,omitempty"`
	Commands             command.Commands     `yaml:"commands,omitempty" json:"commands,omitempty"`
	Clusters             cluster.Clusters     `yaml:"clusters,omitempty" json:"clusters,omitempty"`
	RBACs                []*plugin.RBAC       `yaml:"rbac,omitempty" json:"rbac,omitempty"`
	API                  []*plugin.API        `yaml:"api,omitempty" json:"api,omitempty"`
	JobsDirectory        string               `yaml:"jobs_directory,omitempty" json:"jobs_directory,omitempty"`
	ArchiveDirectory     string               `yaml:"archive_directory,omitempty" json:"archive_directory,omitempty"`
	ResultDirectory      string               `yaml:"result_directory,omitempty" json:"result_directory,omitempty"`
	PluginsDirectory     string               `yaml:"plugin_directory,omitempty" json:"plugin_directory,omitempty"`
	Store                *plugin.Store        `yaml:"store,omitempty" json:"store,omitempty"`
	Pool                 *pool.Pool[*job.Job] `yaml:"pool,omitempty" json:"pool,omitempty"`
	Identity             *plugin.Identity     `yaml:"identity,omitempty" json:"identity,omitempty"`
	Selector             *plugin.Selector     `yaml:"selector,omitempty" json:"selector,omitempty"`
	Admins               *Admins              `yaml:"admins,omitempty" json:"admins,omitempty"`
	Janitor              *janitor.Janitor     `yaml:"janitor,omitempty" json:"janitor,omitempty"`
	HealthCheck          *healthCheckConfig   `yaml:"health_check,omitempty" json:"health_check,omitempty"`
	Metrics              *Metrics             `yaml:"metrics,omitempty" json:"metrics,omitempty"`
	SensitiveContextKeys []string             `yaml:"sensitive_context_keys,omitempty" json:"sensitive_context_keys,omitempty"`
	ShutdownTimeout      int                  `yaml:"shutdown_timeout,omitempty" json:"shutdown_timeout,omitempty"`
	Build                *build.Build         `yaml:"-" json:"-"`
	agentName            string
	compiledIn           []plugin.Plugin
	commandHandlers      map[string]plugin.Handler
	extensions           map[string]http.Handler // by api entry name, set by build
	statuses             *statusCache            // the database's statuses, for routing and health checks
}

// New returns heimdall with its defaults and the given compiled-in plugins, which must include
// exactly one store plugin. Plugins in plugin_directory are added to them at startup. The default
// selector, selector.random, is always compiled in: every build has a working default.
func New(plugins ...plugin.Plugin) *Heimdall {
	return &Heimdall{
		compiledIn:      append([]plugin.Plugin{random.Plugin}, plugins...),
		Server:          newServer(),
		Janitor:         janitor.New(),
		Selector:        &plugin.Selector{Config: plugin.Config{Plugin: defaultSelector}},
		Metrics:         &Metrics{Address: defaultMetricsAddress},
		ShutdownTimeout: defaultShutdownTimeout,
		Build:           build.Info(),
	}
}

// newServer returns the `server:` section with its defaults.
func newServer() *server.Server {
	return &server.Server{
		Address:           defaultAddress,
		ReadTimeout:       defaultReadTimeout,
		WriteTimeout:      defaultWriteTimeout,
		IdleTimeout:       defaultIdleTimeout,
		ReadHeaderTimeout: defaultReadHeaderTimeout,
		MaxRequestBytes:   defaultMaxRequestBytes,
	}
}

// Startup runs in four stages, each doing only its own job:
//
//   - parse: config.LoadYAMLStrict decodes the config. Heimdall has no Init method, so the loader
//     does nothing else.
//   - validate: defaults and catalog checks, no I/O. `heimdall print` stops here; `heimdall
//     validate` also resolves plugin references and checks that their settings decode, without
//     calling any plugin's Init.
//   - build: builds plugins (an rbac plugin's Init may do I/O: Ranger syncs over the network) and
//     wires command handlers and clusters' rbacs.
//   - start: catalog, janitor, pool and the API.
//
// `heimdall server` starts serving /metrics between validate and build, and stops after the drain.

// validate applies defaults and checks commands and clusters. It does no I/O.
func (h *Heimdall) validate() error {

	heimdallContext.AddSensitiveKeys(h.SensitiveContextKeys)

	// set jobs directory if not set
	if h.JobsDirectory == `` {
		h.JobsDirectory = defaultJobsDirectory
	}

	// set archive directory if not set
	if h.ArchiveDirectory == `` {
		h.ArchiveDirectory = defaultArchiveDirectory
	}

	// set result directory if not set
	if h.ResultDirectory == `` {
		h.ResultDirectory = defaultResultDirectory
	}

	if h.Store == nil {
		return errStoreRequired
	}

	if err := h.Admins.check(); err != nil {
		return fmt.Errorf("admins: %w", err)
	}

	// `server:` with nothing under it decodes to nil, and means the defaults
	if h.Server == nil {
		h.Server = newServer()
	}

	// `metrics:` with nothing under it decodes to nil
	if h.Metrics == nil {
		h.Metrics = &Metrics{}
	}
	if err := h.Metrics.check(); err != nil {
		return fmt.Errorf("metrics: %w", err)
	}

	// `selector:` with nothing under it decodes to nil, and means the default
	if h.Selector == nil {
		h.Selector = &plugin.Selector{Config: plugin.Config{Plugin: defaultSelector}}
	}

	// routing tags, defaults and caller patterns
	for _, c := range h.Commands {
		if err := c.Init(); err != nil {
			return fmt.Errorf("command %s: %w", c.ID, err)
		}
	}

	for _, c := range h.Clusters {
		if err := c.Init(); err != nil {
			return fmt.Errorf("cluster %s: %w", c.ID, err)
		}
	}

	if err := h.validateRBAC(); err != nil {
		return err
	}

	if err := h.validateAPI(); err != nil {
		return err
	}

	h.warnShadowedRoutes()
	return nil

}

// validateRBACs checks that every rbac has a unique name and that every rbac a cluster lists exists.
func (h *Heimdall) validateRBAC() error {

	names := make(map[string]bool, len(h.RBACs))
	for i, r := range h.RBACs {
		if r == nil {
			return fmt.Errorf("rbac[%d]: %w", i, cluster.ErrRBACEntryEmpty)
		}
		if r.Name == `` {
			return fmt.Errorf("rbac[%d]: %w", i, plugin.ErrRBACNameRequired)
		}
		if names[r.Name] {
			return fmt.Errorf("rbac %s: %w", r.Name, errRBACNamesNotUnique)
		}
		names[r.Name] = true
	}

	for _, c := range h.Clusters {
		for _, r := range c.RBACs {
			if !names[r.Name] {
				return fmt.Errorf("cluster %s: unknown rbac %q", c.ID, r.Name)
			}
		}
	}

	return nil

}

// resolvePlugins registers the compiled-in plugins and those in plugin_directory, and checks that
// every plugin the config names exists and that its settings decode, without running any Init.
func (h *Heimdall) resolvePlugins() (*plugin.Registry, error) {

	plugins, err := plugin.NewRegistry(h.compiledIn...)
	if err != nil {
		return nil, err
	}

	if h.PluginsDirectory != `` {
		if err := plugins.LoadDir(h.PluginsDirectory); err != nil {
			return nil, fmt.Errorf("plugin_directory: %w", err)
		}
	}

	for _, c := range h.Commands {
		if err := plugins.CheckCommand(c.Plugin, c.Context); err != nil {
			return nil, fmt.Errorf("command %s: %w", c.ID, err)
		}
	}

	if err := h.Store.Resolve(plugins); err != nil {
		return nil, fmt.Errorf("store: %w", err)
	}

	if h.Identity != nil {
		if err := h.Identity.Resolve(plugins); err != nil {
			return nil, fmt.Errorf("identity: %w", err)
		}
	}

	if err := h.Selector.Resolve(plugins); err != nil {
		return nil, fmt.Errorf("selector: %w", err)
	}

	for _, r := range h.RBACs {
		if err := r.Resolve(plugins); err != nil {
			return nil, fmt.Errorf("rbac %s: %w", r.Name, err)
		}
	}

	for _, a := range h.API {
		if err := a.Resolve(plugins); err != nil {
			return nil, fmt.Errorf("api %s: %w", a.Name, err)
		}
	}

	return plugins, nil

}

// build constructs everything the server runs with: plugins, rbacs and command handlers.
func (h *Heimdall) build() error {

	// let's set the agent name
	hostname, err := os.Hostname()
	if err != nil {
		return err
	}
	h.agentName = fmt.Sprintf("%s-%d", strings.ToLower(hostname), time.Now().UnixMicro())

	plugins, err := h.resolvePlugins()
	if err != nil {
		return err
	}

	if err := h.Store.Build(plugins); err != nil {
		return fmt.Errorf("store: %w", err)
	}

	if h.Identity != nil {
		if err := h.Identity.Build(plugins); err != nil {
			return fmt.Errorf("identity: %w", err)
		}
	}

	if err := h.Selector.Build(plugins); err != nil {
		return fmt.Errorf("selector: %w", err)
	}

	rbacsByName := make(map[string]*plugin.RBAC, len(h.RBACs))
	for _, r := range h.RBACs {
		if err := r.Build(plugins); err != nil {
			return fmt.Errorf("rbac %s: %w", r.Name, err)
		}
		rbacsByName[r.Name] = r
	}

	// set command handlers (resolvePlugins checked every plugin exists)
	h.commandHandlers = make(map[string]plugin.Handler)
	for _, c := range h.Commands {
		handler, err := plugins.NewCommand(c.Plugin, c.Context)
		if err != nil {
			return fmt.Errorf("command %s: %w", c.ID, err)
		}
		h.commandHandlers[c.ID] = handler
	}

	// hand each cluster the rbacs it names (validate checked every name exists)
	for _, c := range h.Clusters {
		for _, r := range c.RBACs {
			r.AccessChecker = rbacsByName[r.Name]
		}
	}

	// api plugins, after the store they're handed
	for _, a := range h.API {
		if err := a.Build(plugins); err != nil {
			return fmt.Errorf("api %s: %w", a.Name, err)
		}
	}

	return h.buildExtensions()

}

// Run heimdall service
func (h *Heimdall) Run(args []string) error {

	if len(args) < 2 {
		printUsage()
		return nil
	}

	switch cmd := args[1]; cmd {
	case "version":
		fmt.Println(h.Build)
	case "validate", "print", "server":
		fs := flag.NewFlagSet(cmd, flag.ExitOnError)
		conf := fs.String("conf", "/etc/heimdall/heimdall.yaml", "config file")
		fs.Parse(args[2:])

		err := config.LoadYAMLStrict(*conf, h)
		if err == nil {
			err = h.validate()
		}
		switch cmd {
		case `validate`:
			if err == nil {
				_, err = h.resolvePlugins()
			}
			checkResult := `ok`
			if err != nil {
				checkResult = `check failed`
			}
			fmt.Printf("heimdall: config file %s syntax %s\n", *conf, checkResult)
			return err
		case `print`:
			if err != nil {
				return err
			}
			data, err := yaml.Marshal(h)
			if err != nil {
				return err
			}
			fmt.Println(string(data))
			return nil
		}
		if err != nil {
			return err
		}

		// metrics first: build already records (the first rbac sync), and samples before start are lost
		if err := h.Metrics.start(); err != nil {
			return err
		}
		defer h.Metrics.stop()

		if err := h.build(); err != nil {
			return err
		}

		// size the drain to the container's stop timeout when the deployment passes it in
		if v, err := strconv.Atoi(os.Getenv(shutdownTimeoutEnvVar)); err == nil && v > 0 {
			h.ShutdownTimeout = v
		}

		// the first SIGTERM or interrupt starts a graceful drain; a second one exits immediately
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
		go func() {
			<-ctx.Done()
			stop()
		}()

		// finally start heimdall
		return h.start(ctx)

	default:
		return fmt.Errorf("unknown command %s", cmd)
	}

	return nil

}

// Start serves the API until ctx is done, then drains in-flight work for up to ShutdownTimeout seconds.
func (h *Heimdall) start(ctx context.Context) error {

	level, admins := h.Admins.describe()
	slog.Log(ctx, level, admins)

	if err := h.reconcileCatalog(ctx); err != nil {
		return err
	}

	// routing and health checks follow the statuses the database owns, refreshed until shutdown
	if err := h.loadStatuses(ctx); err != nil {
		return err
	}
	h.warnNotDeleted()

	// start janitor
	if err := h.Janitor.Start(h.Store.Jobs, h.Store.Commands, h.Store.Clusters, h.commandHandlers, h.Clusters, h.agentName); err != nil {
		return err
	}

	// let's start the pool
	if err := h.Pool.Start(h.runAsyncJob, h.getAsyncJobs); err != nil {
		return err
	}

	// on shutdown, stop claiming async jobs while sync requests drain
	context.AfterFunc(ctx, func() {
		fmt.Printf("shutdown: %v, draining, timeout %d seconds\n", context.Cause(ctx), h.ShutdownTimeout)
		h.Pool.Stop()
	})

	timeout := time.Duration(h.ShutdownTimeout) * time.Second
	if err := h.Server.Start(ctx, h.router(), timeout); err != nil {
		return err
	}
	fmt.Println(`shutdown: http requests drained`)

	waitCtx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	if err := h.Pool.Wait(waitCtx); err != nil {
		return fmt.Errorf("shutdown: async jobs: %w", err)
	}
	fmt.Println(`shutdown: async jobs drained`)

	return nil

}

func printUsage() {
	fmt.Fprintln(os.Stderr, "Usage: heimdall <command> [flags]")
	fmt.Fprintln(os.Stderr, "Commands:")
	fmt.Fprintln(os.Stderr, "  version               Print version information")
	fmt.Fprintln(os.Stderr, "  validate [-conf path] Validate configuration file")
	fmt.Fprintln(os.Stderr, "  print    [-conf path] Prints configuration file")
	fmt.Fprintln(os.Stderr, "  server   [-conf path] Start the heimdall server")
}
