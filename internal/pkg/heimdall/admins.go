package heimdall

import (
	"errors"
	"fmt"
	"log/slog"

	"github.com/babourine/x/pkg/set"

	"github.com/patterninc/heimdall/pkg/plugin"
)

var (
	errAdminNameBlank = errors.New(`a name is blank`)

	// ErrAdminOnly answers a caller who isn't an admin with 403.
	ErrAdminOnly = errors.New(`only an admin can do this`)
)

// Admins is the `admins:` config section: the callers who may act on anyone's jobs and set the
// status of commands and clusters. A caller is an admin if their user name is in Users or any of
// their groups is in Groups. Both lists are optional.
//
// Without the section, every identified caller is an admin: a small team behind an
// authenticating proxy needs no second list. Job results are the exception: then only a job's owner
// can read its result. With the section, even empty, only the callers it lists are admins.
type Admins struct {
	Users  set.Set[string] `yaml:"users,omitempty" json:"users,omitempty"`
	Groups set.Set[string] `yaml:"groups,omitempty" json:"groups,omitempty"`
}

// check rejects a blank user or group name: a blank group would match nothing, and a blank user
// would only ever match an anonymous caller.
func (a *Admins) check() error {
	if a == nil {
		return nil
	}
	if a.Users.Has(``) {
		return fmt.Errorf("users: %w", errAdminNameBlank)
	}
	if a.Groups.Has(``) {
		return fmt.Errorf("groups: %w", errAdminNameBlank)
	}
	return nil
}

// has reports whether the caller is an admin. An anonymous caller never is; without an admins
// section, every other caller is.
func (a *Admins) has(c plugin.Caller) bool {
	if c.User == `` {
		return false
	}
	if a == nil {
		return true
	}
	if a.Users.Has(c.User) {
		return true
	}
	for g := range c.Groups {
		if a.Groups.Has(g) {
			return true
		}
	}
	return false
}

// describe says who the admins are, for the startup log: a warning when there's no section.
func (a *Admins) describe() (slog.Level, string) {
	if a == nil {
		return slog.LevelWarn, `no admins section: every identified caller is an admin, but only a job's owner can read its result`
	}
	return slog.LevelInfo, fmt.Sprintf("admins: %d users, %d groups", a.Users.Len(), a.Groups.Len())
}
