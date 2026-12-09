package heimdall

import (
	"errors"
	"fmt"

	"github.com/babourine/x/pkg/set"

	"github.com/patterninc/heimdall/pkg/plugin"
)

var errAdminNameBlank = errors.New(`a name is blank`)

// Admins is the `admins:` config section: the callers who may act on anyone's jobs and set the
// status of commands and clusters. A caller is an admin if their user name is in Users or any of
// their groups is in Groups. Both lists are optional.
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

// has reports whether the caller is an admin. An anonymous caller never is.
func (a *Admins) has(c plugin.Caller) bool {
	if a == nil || c.User == `` {
		return false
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
