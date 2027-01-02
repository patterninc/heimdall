package ranger

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"github.com/babourine/x/pkg/telemetry"

	"github.com/patterninc/heimdall/internal/pkg/sql/parser"
	"github.com/patterninc/heimdall/internal/pkg/sql/parser/factory"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// Plugin registers Apache Ranger as rbac.ranger.
var Plugin = plugin.RBACPlugin(`ranger`, New)

const defaultSyncIntervalInMinutes = 5

var (
	telemetryPackage         = telemetry.NewPackage(`rbac/ranger`)
	telemetryRangerSyncState = telemetryPackage.Method(`rangerSyncState`)

	// per Ranger service, as of its last good sync: several rbacs can each sync their own
	telemetryRangerUsers    = telemetry.Gauge(`ranger_users`, `Apache Ranger users at the last sync`, telemetry.WithLabels([]string{`service`}))
	telemetryRangerPolicies = telemetry.Gauge(`ranger_policies`, `Apache Ranger policies at the last sync`, telemetry.WithLabels([]string{`service`}))
	telemetryRangerLastSync = telemetry.Gauge(`ranger_last_sync_timestamp_seconds`, `When Apache Ranger permissions were last synced, in Unix seconds`, telemetry.WithLabels([]string{`service`}))
)

var (
	ErrRangerClientConfigIsRequired         = errors.New("ranger client is required")
	ErrRangerParserConfigIsRequired         = errors.New("ranger parser is required")
	ErrRangerParserTypeIsRequired           = errors.New("ranger parser.type is required")
	ErrRangerParserDefaultCatalogIsRequired = errors.New("ranger parser.default_catalog is required")
	ErrRangerUnsupportedParserType          = errors.New("unsupported ranger parser.type. supported types: trino")
	ErrRangerSyncIntervalNotPositive        = errors.New("ranger sync_interval_in_minutes must be positive")
)

// Ranger checks queries against Apache Ranger policies, which it syncs from Ranger at Init and
// then every SyncIntervalInMinutes. Its settings come from the rbac's `context:`; see UnmarshalYAML.
type Ranger struct {
	ServiceName           string
	Client                Client
	SyncIntervalInMinutes int
	AccessReceiver        parser.AccessReceiver
	// permissionsByUser is replaced whole by SyncState, never modified in place, so HasAccess can
	// read it while a sync runs.
	permissionsByUser atomic.Pointer[map[string]*userPermissions]
}

type parserConfig struct {
	Type           string `yaml:"type,omitempty" json:"type,omitempty"`
	DefaultCatalog string `yaml:"default_catalog,omitempty" json:"default_catalog,omitempty"`
}

type clientConfig struct {
	Endpoint string `yaml:"endpoint,omitempty" json:"endpoint,omitempty"`
	Username string `yaml:"username,omitempty" json:"username,omitempty"`
	Password string `yaml:"password,omitempty" json:"password,omitempty"`
}

type userPermissions struct {
	AllowPolicies map[parser.Action][]*Policy
	DenyPolicies  map[parser.Action][]*Policy
}

func (r *Ranger) Init() error {
	// an rbac without a context never reaches UnmarshalYAML
	if r.Client == nil {
		return ErrRangerClientConfigIsRequired
	}
	if r.AccessReceiver == nil {
		return ErrRangerParserConfigIsRequired
	}
	// first time lets sync state explicitly
	if err := r.SyncState(); err != nil {
		return err
	}
	go func() {
		ticker := time.NewTicker(time.Duration(r.SyncIntervalInMinutes) * time.Minute)
		defer ticker.Stop()

		for range ticker.C {
			// the sync's metrics count the failure; only this log says why
			if err := r.SyncState(); err != nil {
				slog.Warn("ranger sync failed, keeping the last good state", "service", r.ServiceName, "error", err)
			}
		}
	}()
	return nil
}

func (r *Ranger) HasAccess(_ context.Context, user string, query string) (bool, error) {
	user = strings.ToLower(user)
	var permissions *userPermissions
	if byUser := r.permissionsByUser.Load(); byUser != nil {
		permissions = (*byUser)[user]
	}
	if permissions == nil {
		slog.Info("ranger: user not in any policy, access denied", "service", r.ServiceName, "user", user)
		return false, nil
	}
	accessList, err := r.AccessReceiver.ParseAccess(query)
	if err != nil {
		return false, err
	}

	for _, access := range accessList {
		for _, permission := range permissions.DenyPolicies[access.Action()] {
			if permission.doesControlAnAccess(access) {
				slog.Info("ranger: access denied by policy", "service", r.ServiceName, "user", user, "policy", permission.Name, "action", access.Action(), "resource", access.QualifiedName())
				return false, nil
			}
		}
		foundAllowPolicy := false
		for _, permission := range permissions.AllowPolicies[access.Action()] {
			if permission.doesControlAnAccess(access) {
				slog.Debug("ranger: access allowed by policy", "service", r.ServiceName, "user", user, "policy", permission.Name, "action", access.Action(), "resource", access.QualifiedName())
				foundAllowPolicy = true
				break
			}
		}
		if !foundAllowPolicy {
			slog.Info("ranger: access denied, no policy allows it", "service", r.ServiceName, "user", user, "action", access.Action(), "resource", access.QualifiedName())
			return false, nil
		}
	}
	return true, nil
}

func (r *Ranger) SyncState() error {

	defer telemetryRangerSyncState.Latency(time.Now())

	// the first sync reads INVALID_INPUT_DATA as "no policies" or "no users", as heimdall always has.
	// Later ones fail instead, so the last good state isn't replaced by an empty one
	firstSync := r.permissionsByUser.Load() == nil

	// receive all policies from ranger
	policies, err := r.Client.GetPolicies(r.ServiceName)
	if firstSync && errors.Is(err, errInvalidInput) {
		policies, err = nil, nil
	}
	if err != nil {
		telemetryRangerSyncState.Error("policies")
		return err
	}

	// receive all users and their groups from ranger
	users, err := r.Client.GetUsers()
	if firstSync && errors.Is(err, errInvalidInput) {
		users, err = nil, nil
	}
	if err != nil {
		telemetryRangerSyncState.Error("users")
		return err
	}

	// map users by their groups
	usersByGroup := map[string][]string{}
	for _, user := range users {
		for _, gName := range user.GroupNameList {
			usersByGroup[gName] = append(usersByGroup[gName], user.Name)
		}
	}

	// collect all allow and deny permissions by user
	newPermissionsByUser := map[string]*userPermissions{}
	for _, policy := range policies {
		// skip disabled policies
		if !policy.IsEnabled {
			continue
		}
		// skip policies that do not have catalog, schema, or table defined
		if policy.Resources == nil || policy.Resources.Catalog == nil || policy.Resources.Schema == nil || policy.Resources.Table == nil {
			// Skip policies that do not have catalog, schema, or table defined
			continue
		}

		// initialize policy and preprocess its values for faster matching
		if err := policy.init(); err != nil {
			telemetryRangerSyncState.Error("policy_init")
			return err
		}

		// collect controlled actions by user
		controlledActions := policy.getControlledActions(usersByGroup)

		// assign allowed actions to users
		for userName, actions := range controlledActions.allowedActionsByUser {
			// initialize user permissions if not exists
			if _, ok := newPermissionsByUser[userName]; !ok {
				newPermissionsByUser[userName] = &userPermissions{
					AllowPolicies: map[parser.Action][]*Policy{},
					DenyPolicies:  map[parser.Action][]*Policy{},
				}
			}
			for _, action := range actions {
				newPermissionsByUser[userName].AllowPolicies[action] = append(newPermissionsByUser[userName].AllowPolicies[action], policy)
			}
		}

		// assign denied actions to users
		for userName, actions := range controlledActions.deniedActionsByUser {
			// initialize user permissions if not exists
			if _, ok := newPermissionsByUser[userName]; !ok {
				newPermissionsByUser[userName] = &userPermissions{
					AllowPolicies: map[parser.Action][]*Policy{},
					DenyPolicies:  map[parser.Action][]*Policy{},
				}
			}
			for _, action := range actions {
				newPermissionsByUser[userName].DenyPolicies[action] = append(newPermissionsByUser[userName].DenyPolicies[action], policy)
			}
		}
	}

	r.permissionsByUser.Store(&newPermissionsByUser)

	telemetryRangerUsers.Set(float64(len(users)), r.ServiceName)
	telemetryRangerPolicies.Set(float64(len(policies)), r.ServiceName)
	telemetryRangerLastSync.Set(float64(time.Now().Unix()), r.ServiceName)
	telemetryRangerSyncState.Success()

	return nil
}

// UnmarshalYAML decodes the rbac's `context:`:
//
//	service_name: trino
//	sync_interval_in_minutes: 5    # optional, default 5
//	client:
//	  endpoint: https://ranger.example.com
//	  username: heimdall
//	  password: ...
//	parser:
//	  type: trino
//	  default_catalog: hive
//
// It takes the unmarshal func rather than a node so that the caller's decoder, and with it its
// rejection of unknown keys, decodes the settings too.
func (r *Ranger) UnmarshalYAML(unmarshal func(any) error) error {
	raw := struct {
		ServiceName           string        `yaml:"service_name"`
		SyncIntervalInMinutes int           `yaml:"sync_interval_in_minutes"`
		Client                *clientConfig `yaml:"client"`
		Parser                *parserConfig `yaml:"parser"`
	}{SyncIntervalInMinutes: r.SyncIntervalInMinutes}

	if err := unmarshal(&raw); err != nil {
		return err
	}

	if raw.Client == nil {
		return ErrRangerClientConfigIsRequired
	}
	if raw.Parser == nil {
		return ErrRangerParserConfigIsRequired
	}
	if raw.Parser.Type == "" {
		return ErrRangerParserTypeIsRequired
	}
	if raw.Parser.DefaultCatalog == "" {
		return ErrRangerParserDefaultCatalogIsRequired
	}
	if raw.SyncIntervalInMinutes <= 0 {
		return ErrRangerSyncIntervalNotPositive
	}

	accessReceiver, err := factory.CreateParserByType(raw.Parser.Type, raw.Parser.DefaultCatalog)
	if err != nil {
		return ErrRangerUnsupportedParserType
	}

	r.ServiceName = raw.ServiceName
	r.SyncIntervalInMinutes = raw.SyncIntervalInMinutes
	r.Client = NewClient(raw.ServiceName, raw.Client.Endpoint, raw.Client.Username, raw.Client.Password)
	r.AccessReceiver = accessReceiver

	return nil
}

// New returns a Ranger with its defaults, ready for its settings.
func New() *Ranger {
	return &Ranger{SyncIntervalInMinutes: defaultSyncIntervalInMinutes}
}
