package heimdall

import (
	"encoding/json"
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

// query turns the filter into the store's query. It returns false when the filter can match
// nothing: its status list names only unknown statuses.
func (f *catalogFilter) query() (plugin.CatalogQuery, bool) {

	statuses, ok := parseStatuses(f.Status, func(name string) (s status.Status, err error) {
		return s, json.Unmarshal([]byte(strconv.Quote(name)), &s)
	})

	return plugin.CatalogQuery{
		ID: f.ID, Name: f.Name, Version: f.Version, User: f.Username, Plugin: f.Plugin, Statuses: statuses,
	}, ok

}

// parseStatuses parses a comma-separated list of status names, in any case. An unknown name
// matches no row, as it always has: it's dropped, and a list of only unknown names returns false.
func parseStatuses[T any](list string, parse func(string) (T, error)) ([]T, bool) {

	var statuses []T
	named := false
	for _, name := range strings.Split(list, `,`) {
		if name = strings.TrimSpace(name); name == `` {
			continue
		}
		named = true
		if s, err := parse(name); err == nil {
			statuses = append(statuses, s)
		}
	}

	return statuses, !named || len(statuses) > 0

}
