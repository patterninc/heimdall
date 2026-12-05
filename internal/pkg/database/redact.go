package database

import (
	"net/url"
	"strings"
)

const redactedValue = `REDACTED`

// MarshalYAML is used by `heimdall print`: the database config without its password. The fields
// are listed explicitly because copying Database would copy its sync.Once; keep them in sync with
// the config fields of Database.
func (d *Database) MarshalYAML() (any, error) {
	return struct {
		ConnectionString string `yaml:"connection_string,omitempty"`
		MaxOpenConns     int    `yaml:"max_open_conns,omitempty"`
		MaxIdleConns     int    `yaml:"max_idle_conns,omitempty"`
	}{redactDSN(d.ConnectionString), d.MaxOpenConns, d.MaxIdleConns}, nil
}

// redactDSN hides the password in a connection string. A URL keeps everything else, so print still
// shows the host and database. A key=value DSN that mentions a password is redacted whole: parsing
// libpq's quoting rules to keep the rest isn't worth the code.
func redactDSN(dsn string) string {
	if u, err := url.Parse(dsn); err == nil && u.Scheme != `` {
		if _, hasPassword := u.User.Password(); hasPassword {
			u.User = url.UserPassword(u.User.Username(), redactedValue)
		}
		if query := u.Query(); query.Has(`password`) {
			query.Set(`password`, redactedValue)
			u.RawQuery = query.Encode()
		}
		return u.String()
	}
	if strings.Contains(strings.ToLower(dsn), `password`) {
		return redactedValue
	}
	return dsn
}
