package heimdall

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"net/http/httputil"
	"net/http/pprof"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/babourine/x/pkg/build"
	"github.com/babourine/x/pkg/config"
	"github.com/gorilla/mux"
	"gopkg.in/yaml.v3"

	"github.com/patterninc/heimdall/internal/pkg/database"
	"github.com/patterninc/heimdall/internal/pkg/janitor"
	"github.com/patterninc/heimdall/internal/pkg/pool"
	"github.com/patterninc/heimdall/internal/pkg/rbac"
	"github.com/patterninc/heimdall/internal/pkg/server"
	heimdallContext "github.com/patterninc/heimdall/pkg/context"
	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/command"
	"github.com/patterninc/heimdall/pkg/object/job"
	"github.com/patterninc/heimdall/pkg/plugin"
	rbacI "github.com/patterninc/heimdall/pkg/rbac"
)

const (
	defaultJobsDirectory     = `/tmp/heimdall`
	defaultArchiveDirectory  = defaultJobsDirectory + `/archive`
	defaultResultDirectory   = defaultJobsDirectory + `/result`
	defaultAPIPrefix         = `/api/v1`
	methodPOST               = `POST`
	methodPUT                = `PUT`
	methodGET                = `GET`
	webUIProxyScheme         = `http`
	webUIProxyHost           = `127.0.0.1:3000`
	webUIUsernameHeader      = `X-Heimdall-User`
	webUIVersionHeader       = `X-Heimdall-Version`
	defaultUsername          = `user@heimdall`
	defaultAddress           = `0.0.0.0:9090`
	defaultReadTimeout       = 15   // seconds
	defaultWriteTimeout      = 15   // seconds
	defaultIdleTimeout       = 30   // seconds
	defaultReadHeaderTimeout = 2    // seconds
	defaultJanitorKeepalive  = 5    // seconds
	defaultStaleJob          = 45   // seconds
	defaultAWOLTimeout       = 3600 // seconds
	defaultCleanInterval     = 60   // seconds
	defaultShutdownTimeout   = 30   // seconds
	shutdownTimeoutEnvVar    = `HEIMDALL_SHUTDOWN_TIMEOUT`

	// API request bodies above this get 413; heimdall's largest expected body is ~100 KiB
	defaultMaxRequestBytes = 1 << 20
)

var ErrIdentityPluginRequired = fmt.Errorf("identity: plugin is required")

type Heimdall struct {
	Server               *server.Server       `yaml:"server,omitempty" json:"server,omitempty"`
	Commands             command.Commands     `yaml:"commands,omitempty" json:"commands,omitempty"`
	Clusters             cluster.Clusters     `yaml:"clusters,omitempty" json:"clusters,omitempty"`
	RBACs                rbac.RBACs           `yaml:"rbacs,omitempty" json:"rbacs,omitempty"`
	JobsDirectory        string               `yaml:"jobs_directory,omitempty" json:"jobs_directory,omitempty"`
	ArchiveDirectory     string               `yaml:"archive_directory,omitempty" json:"archive_directory,omitempty"`
	ResultDirectory      string               `yaml:"result_directory,omitempty" json:"result_directory,omitempty"`
	PluginsDirectory     string               `yaml:"plugin_directory,omitempty" json:"plugin_directory,omitempty"`
	Database             *database.Database   `yaml:"database,omitempty" json:"database,omitempty"`
	Pool                 *pool.Pool[*job.Job] `yaml:"pool,omitempty" json:"pool,omitempty"`
	Identity             *plugin.Config       `yaml:"identity,omitempty" json:"identity,omitempty"`
	Janitor              *janitor.Janitor     `yaml:"janitor,omitempty" json:"janitor,omitempty"`
	HealthCheck          *healthCheckConfig   `yaml:"health_check,omitempty" json:"health_check,omitempty"`
	SensitiveContextKeys []string             `yaml:"sensitive_context_keys,omitempty" json:"sensitive_context_keys,omitempty"`
	ShutdownTimeout      int                  `yaml:"shutdown_timeout,omitempty" json:"shutdown_timeout,omitempty"`
	Build                *build.Build         `yaml:"-" json:"-"`
	agentName            string
	compiledIn           []plugin.Plugin
	identity             plugin.Identifier // built from Identity; nil: every caller is anonymous
	commandHandlers      map[string]plugin.Handler
}

// New returns heimdall with its defaults and the given compiled-in plugins. Plugins in
// plugin_directory are added to them at startup.
func New(plugins ...plugin.Plugin) *Heimdall {
	return &Heimdall{
		compiledIn: plugins,
		Server: &server.Server{
			Address:           defaultAddress,
			ReadTimeout:       defaultReadTimeout,
			WriteTimeout:      defaultWriteTimeout,
			IdleTimeout:       defaultIdleTimeout,
			ReadHeaderTimeout: defaultReadHeaderTimeout,
			MaxRequestBytes:   defaultMaxRequestBytes,
		},
		Janitor: &janitor.Janitor{
			Keepalive:     defaultJanitorKeepalive,
			StaleJob:      defaultStaleJob,
			AWOLTimeout:   defaultAWOLTimeout,
			CleanInterval: defaultCleanInterval,
		},
		ShutdownTimeout: defaultShutdownTimeout,
		Build:           build.Info(),
	}
}

// Startup runs in four stages, each doing only its own job:
//
//   - parse: config.LoadYAMLStrict decodes the config. Heimdall has no Init method, so the loader
//     does nothing else.
//   - validate: defaults and catalog checks, no I/O. `heimdall print` stops here; `heimdall
//     validate` also resolves plugin references.
//   - build: builds plugins, runs RBAC Init (Ranger syncs over the network), wires command handlers.
//   - start: database, janitor, pool and the API.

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

	return nil

}

// resolvePlugins registers the compiled-in plugins and those in plugin_directory, and checks that
// every plugin the config names exists, without constructing any.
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
		if _, err := plugins.Resolve(plugin.KindCommand, c.Plugin); err != nil {
			return nil, fmt.Errorf("command %s: %w", c.ID, err)
		}
	}

	if h.Identity != nil {
		if h.Identity.Plugin == `` {
			return nil, ErrIdentityPluginRequired
		}
		if _, err := plugins.Resolve(plugin.KindIdentity, h.Identity.Plugin); err != nil {
			return nil, fmt.Errorf("identity: %w", err)
		}
	}

	return plugins, nil

}

// build constructs everything the server runs with: plugins, RBACs and command handlers.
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

	if h.Identity != nil {
		if h.identity, err = plugins.NewIdentity(h.Identity.Plugin, h.Identity.Context); err != nil {
			return fmt.Errorf("identity: %w", err)
		}
	}

	rbacsByName := map[string]rbacI.RBAC{}
	for rbacName, r := range h.RBACs {
		if err := r.Init(); err != nil {
			return fmt.Errorf("failed to init rbac %s: %w", rbacName, err)
		}
		rbacsByName[rbacName] = r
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

	// set RBACs for each cluster
	for _, c := range h.Clusters {
		for _, rbacName := range c.RBACNames {
			r, found := rbacsByName[rbacName]
			if !found {
				return fmt.Errorf("failed to find rbac %s for cluster %s", rbacName, c.Name)
			}
			c.RBACs = append(c.RBACs, r)
		}
	}

	return nil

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

	// register commands to db
	for _, c := range h.Commands {
		if err := h.commandUpsert(c); err != nil {
			return err
		}
	}

	// register clusters to db
	for _, c := range h.Clusters {
		if err := h.clusterUpsert(c); err != nil {
			return err
		}
	}

	// start janitor
	if err := h.Janitor.Start(h.Database, h.commandHandlers, h.Clusters); err != nil {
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

// router builds the HTTP handler: auth middleware, API routes, metrics, pprof (ENABLE_DEBUG=true),
// the API catch-all, and the web UI proxy for everything else. Route order matters: mux matches
// in registration order.
func (h *Heimdall) router() *mux.Router {

	// set routes
	router := mux.NewRouter()

	// let's set auth middleware so we could use it to call a plugin
	router.Use(h.auth)

	// set API routes
	apiRouter := router.PathPrefix(defaultAPIPrefix).Subrouter()
	apiRouter.Use(h.limitRequestBody)

	// job(s) endpoints...
	apiRouter.Methods(methodGET).Path(`/job/statuses`).HandlerFunc(payloadHandler(h.getJobStatuses))
	apiRouter.Methods(methodGET).Path(`/job/{id}/status`).HandlerFunc(payloadHandler(h.getJobStatus))
	apiRouter.Methods(methodPOST).Path(`/job/{id}/cancel`).HandlerFunc(payloadHandler(h.cancelJob))
	apiRouter.Methods(methodGET).Path(`/job/{id}/{file}`).HandlerFunc(h.getJobFile)
	apiRouter.Methods(methodGET).Path(`/job/{id}`).HandlerFunc(payloadHandler(h.getJob))
	apiRouter.Methods(methodGET).Path(`/jobs`).HandlerFunc(payloadHandler(h.getJobs))
	apiRouter.Methods(methodPOST).Path(`/job`).HandlerFunc(payloadHandler(h.submitJob))
	apiRouter.Methods(methodGET).Path(`/command/statuses`).HandlerFunc(payloadHandler(h.getCommandStatuses))
	apiRouter.Methods(methodGET).Path(`/command/{id}/status`).HandlerFunc(payloadHandler(h.getCommandStatus))
	apiRouter.Methods(methodPUT).Path(`/command/{id}/status`).HandlerFunc(payloadHandler(h.updateCommandStatus))
	apiRouter.Methods(methodPUT).Path(`/command/{id}`).HandlerFunc(payloadHandler(h.submitCommand))
	apiRouter.Methods(methodGET).Path(`/command/{id}`).HandlerFunc(payloadHandler(h.getCommand))
	apiRouter.Methods(methodGET).Path(`/commands`).HandlerFunc(payloadHandler(h.getCommands))
	apiRouter.Methods(methodGET).Path(`/cluster/statuses`).HandlerFunc(payloadHandler(h.getClusterStatuses))
	apiRouter.Methods(methodGET).Path(`/clusters/health`).HandlerFunc(h.getClustersHealth)
	apiRouter.Methods(methodGET).Path(`/cluster/{id}/health`).HandlerFunc(payloadHandler(h.getClusterHealth))
	apiRouter.Methods(methodGET).Path(`/cluster/{id}/status`).HandlerFunc(payloadHandler(h.getClusterStatus))
	apiRouter.Methods(methodPUT).Path(`/cluster/{id}/status`).HandlerFunc(payloadHandler(h.updateClusterStatus))
	apiRouter.Methods(methodPUT).Path(`/cluster/{id}`).HandlerFunc(payloadHandler(h.submitCluster))
	apiRouter.Methods(methodGET).Path(`/cluster/{id}`).HandlerFunc(payloadHandler(h.getCluster))
	apiRouter.Methods(methodGET).Path(`/clusters`).HandlerFunc(payloadHandler(h.getClusters))

	// metrics endpoint - proxy to metrics service
	router.Path(`/metrics`).HandlerFunc(metricsRouteHandler)

	if os.Getenv("ENABLE_DEBUG") == "true" {
		router.PathPrefix(`/debug/pprof/`).HandlerFunc(pprof.Index)
	}
	// unmatched API requests, wrong methods included, get a JSON 404 here and never fall through to
	// the web UI. (No 405: in gorilla/mux 1.8.1 subrouters, later routes clear a method mismatch.)
	// mux skips router.Use middleware for a NotFoundHandler, so it runs auth itself: rejected
	// credentials get 401 here as on every other route.
	apiRouter.NotFoundHandler = h.auth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeAPIError(w, fmt.Errorf("%w: %s %s", ErrUnknownEndpoint, r.Method, r.URL.Path), nil)
	}))

	// pass everything else to nextjs Web UI
	router.PathPrefix(`/`).Handler(http.StripPrefix(`/`, http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {

			proxy := httputil.NewSingleHostReverseProxy(&url.URL{
				Scheme: webUIProxyScheme,
				Host:   webUIProxyHost,
			})

			// pass the username to web UI
			username := defaultUsername
			if u := getUsername(r); u != `` {
				username = u
			}

			r.Header.Set(webUIUsernameHeader, username)
			r.Header.Set(webUIVersionHeader, h.Build.Version)

			proxy.ServeHTTP(w, r)

		}),
	))

	return router

}

func printUsage() {
	fmt.Fprintln(os.Stderr, "Usage: heimdall <command> [flags]")
	fmt.Fprintln(os.Stderr, "Commands:")
	fmt.Fprintln(os.Stderr, "  version               Print version information")
	fmt.Fprintln(os.Stderr, "  validate [-conf path] Validate configuration file")
	fmt.Fprintln(os.Stderr, "  print    [-conf path] Prints configuration file")
	fmt.Fprintln(os.Stderr, "  server   [-conf path] Start the heimdall server")
}
