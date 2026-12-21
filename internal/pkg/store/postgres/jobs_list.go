package postgres

import (
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"text/template"

	"github.com/patterninc/heimdall/pkg/object/job"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// queryJobsList is the job list query. Every filter is a parameter. Only the sort is templated,
// and only from jobsOrders, so request input never reaches the SQL text.
//
//go:embed queries/job/list.sql
var queryJobsList string

// maxJobsPage is the largest page List returns, and its size when the query names none.
const maxJobsPage = 101

// jobsOrder is one way to sort the job list. system_job_id breaks ties, so paging never skips or
// repeats a job, even when many share a sort value.
type jobsOrder struct {
	column  string             // the sort column
	sqlType string             // the column's type: the cursor's value is passed back as one
	value   func(*job.Job) any // a job's value in the column, for the next page's cursor
	asc     string             // the list query sorted ascending
	desc    string             // and descending
}

func (o *jobsOrder) query(ascending bool) string {
	if ascending {
		return o.asc
	}
	return o.desc
}

var jobsOrders = newJobsOrders()

func newJobsOrders() map[plugin.JobsOrder]*jobsOrder {

	orders := map[plugin.JobsOrder]*jobsOrder{
		plugin.OrderBySubmitted: {column: `j.system_job_id`, sqlType: `bigint`, value: func(j *job.Job) any { return j.SystemID }},
		plugin.OrderByID:        {column: `j.job_id`, sqlType: `text`, value: func(j *job.Job) any { return j.ID }},
		plugin.OrderByCreated:   {column: `j.created_at`, sqlType: `bigint`, value: func(j *job.Job) any { return j.CreatedAt }},
		plugin.OrderByUpdated:   {column: `j.updated_at`, sqlType: `bigint`, value: func(j *job.Job) any { return j.UpdatedAt }},
	}

	tmpl := template.Must(template.New(`list.sql`).Parse(queryJobsList))
	render := func(o *jobsOrder, direction, cmp string) string {
		var b strings.Builder
		if err := tmpl.Execute(&b, map[string]string{`Column`: o.column, `Type`: o.sqlType, `Direction`: direction, `Cmp`: cmp}); err != nil {
			panic(err) // the template and its data are constants: this is a bug, caught by any test
		}
		return b.String()
	}
	for _, o := range orders {
		o.asc, o.desc = render(o, `asc`, `>`), render(o, `desc`, `<`)
	}

	return orders

}

// jobsCursor is the position after the last job on a page: its sort value and system id, as
// base64-encoded JSON. It's opaque to clients.
type jobsCursor struct {
	Value any   `json:"v"`
	ID    int64 `json:"i"`

	value any // Value as the sort column's type
}

func encodeJobsCursor(value any, systemID int64) string {
	raw, _ := json.Marshal(jobsCursor{Value: value, ID: systemID}) // numbers and strings always marshal
	return base64.StdEncoding.EncodeToString(raw)
}

// decodeJobsCursor reads a cursor for a list sorted by order. A cursor that isn't one of ours, or
// was made for a different sort, is ErrInvalidCursor.
func decodeJobsCursor(s string, order *jobsOrder) (*jobsCursor, error) {

	raw, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", plugin.ErrInvalidCursor, err)
	}

	var c jobsCursor
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("%w: %w", plugin.ErrInvalidCursor, err)
	}

	switch v := c.Value.(type) {
	case float64: // JSON numbers decode as float64
		if order.sqlType == `bigint` {
			c.value = int64(v)
		}
	case string:
		if order.sqlType == `text` {
			c.value = v
		}
	}
	if c.value == nil {
		return nil, fmt.Errorf("%w: sort value %v doesn't fit the sort", plugin.ErrInvalidCursor, c.Value)
	}

	return &c, nil

}
