package heimdall

import (
	"strconv"
	"strings"

	jobStatus "github.com/patterninc/heimdall/pkg/object/job/status"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// jobsFilter is the query string of GET /jobs. ID, Name, Version, Username, Command and Cluster are
// patterns, as SQL `like` matches; command and cluster match their names. Status is a
// comma-separated list of status names, Tags a comma-separated list of tags the job must all have.
//
// Paging: OrderBy is id, created_at or updated_at (anything else sorts by submission), Direction
// asc or desc (the default). Cursor is the next_cursor of the previous page. Limit caps the page.
type jobsFilter struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Version   string `json:"version"`
	Username  string `json:"username"`
	Command   string `json:"command"`
	Cluster   string `json:"cluster"`
	Status    string `json:"status"`
	Tags      string `json:"tags"`
	OrderBy   string `json:"order_by"`
	Direction string `json:"direction"`
	Cursor    string `json:"cursor"`
	Limit     string `json:"limit"`
}

// query turns the filter into the store's query. It returns false when the filter can match
// nothing: its status list names only unknown statuses. An unknown order_by or direction, or a
// limit that isn't a positive number, falls back to the default.
func (f *jobsFilter) query() (plugin.JobsQuery, bool) {

	statuses, ok := parseStatuses(f.Status, func(name string) (s jobStatus.Status, err error) {
		return s, s.UnmarshalYAML(func(v any) error { *v.(*string) = name; return nil })
	})

	var tags []string
	for _, tag := range strings.Split(f.Tags, `,`) {
		if tag = strings.TrimSpace(tag); tag != `` {
			tags = append(tags, tag)
		}
	}

	q := plugin.JobsQuery{
		ID: f.ID, Name: f.Name, Version: f.Version, User: f.Username, Command: f.Command, Cluster: f.Cluster,
		Statuses: statuses, Tags: tags,
		Ascending: strings.EqualFold(f.Direction, `asc`),
		Cursor:    f.Cursor,
	}

	switch order := plugin.JobsOrder(f.OrderBy); order {
	case plugin.OrderByID, plugin.OrderByCreated, plugin.OrderByUpdated:
		q.OrderBy = order
	}

	if n, err := strconv.Atoi(f.Limit); err == nil && n > 0 {
		q.Limit = n
	}

	return q, ok

}
