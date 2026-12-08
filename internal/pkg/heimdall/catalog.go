package heimdall

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/patterninc/heimdall/pkg/object/status"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// catalogFilter is the query string of GET /commands and GET /clusters. Every field but Status is
// a pattern, as SQL `like` matches: `%` matches any run of characters and `_` any one. Status is a
// comma-separated list of status names. plugin filters commands only.
type catalogFilter struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Version  string `json:"version"`
	Username string `json:"username"`
	Plugin   string `json:"plugin"`
	Status   string `json:"status"`
}

// query turns the filter into the store's query. An unknown status name is the client's mistake.
func (f *catalogFilter) query() (plugin.CatalogQuery, error) {

	q := plugin.CatalogQuery{ID: f.ID, Name: f.Name, Version: f.Version, User: f.Username, Plugin: f.Plugin}

	for _, name := range strings.Split(f.Status, `,`) {
		if name = strings.TrimSpace(name); name == `` {
			continue
		}
		var s status.Status
		if err := json.Unmarshal([]byte(strconv.Quote(name)), &s); err != nil {
			return q, fmt.Errorf("%w: status: %w", ErrBadRequest, err)
		}
		q.Statuses = append(q.Statuses, s)
	}

	return q, nil

}
