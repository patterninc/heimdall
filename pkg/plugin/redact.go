package plugin

import (
	"net/url"
	"strings"

	heimdallContext "github.com/patterninc/heimdall/pkg/context"
)

const redactedValue = `REDACTED`

// redacted is the store's settings for printing. Context's marshallers redact its sensitive keys;
// this also hides the password inside any connection string among the values.
func (s Store) redacted() *heimdallContext.Context {
	return redactContext(s.settings)
}

// redactContext returns a copy of c with the password inside every connection string or URL among
// its values hidden. Its sensitive keys are left to Context's marshallers.
func redactContext(c *heimdallContext.Context) *heimdallContext.Context {
	if c == nil {
		return nil
	}
	out := heimdallContext.Context{}
	for k, v := range *c {
		out[k] = redactDSNs(v)
	}
	return &out
}

func redactDSNs(v any) any {
	switch t := v.(type) {
	case string:
		return redactDSN(t)
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, item := range t {
			out[k] = redactDSNs(item)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = redactDSNs(item)
		}
		return out
	default:
		return v
	}
}

// redactDSN hides the password in a connection string. A URL keeps everything else, so print still
// shows the host and database. A key=value DSN that mentions a password is redacted whole: parsing
// libpq's quoting rules to keep the rest isn't worth the code. So is anything that doesn't parse,
// because we can't tell where its password is (a bad escape like `s3%cret` fails url.Parse, and
// u.Query() would silently drop such a pair). Other strings are left as they are.
func redactDSN(dsn string) string {
	u, err := url.Parse(dsn)
	if err != nil {
		return redactedValue
	}
	if u.Scheme != `` {
		query, err := url.ParseQuery(u.RawQuery)
		if err != nil {
			return redactedValue
		}
		if _, hasPassword := u.User.Password(); hasPassword {
			u.User = url.UserPassword(u.User.Username(), redactedValue)
		}
		if query.Has(`password`) {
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
