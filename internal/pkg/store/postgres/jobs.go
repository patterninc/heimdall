package postgres

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"time"

	"github.com/hladush/go-telemetry/pkg/telemetry"
	"github.com/lib/pq"

	"github.com/patterninc/heimdall/pkg/object"
	"github.com/patterninc/heimdall/pkg/object/job"
	"github.com/patterninc/heimdall/pkg/plugin"
)

//go:embed queries/job/insert.sql
var queryJobInsert string

//go:embed queries/job/active_insert.sql
var queryActiveJobInsert string

//go:embed queries/job/tags_insert.sql
var queryJobTagsInsert string

//go:embed queries/job/cluster_tags_insert.sql
var queryJobClusterTagsInsert string

//go:embed queries/job/command_tags_insert.sql
var queryJobCommandTagsInsert string

//go:embed queries/job/select.sql
var queryJobSelect string

//go:embed queries/job/status_select.sql
var queryJobStatusSelect string

//go:embed queries/job/status_cancel_update.sql
var queryJobCancelUpdate string

//go:embed queries/job/tags_select.sql
var queryJobTagsSelect string

//go:embed queries/job/cluster_tags_select.sql
var queryJobClusterTagsSelect string

//go:embed queries/job/command_tags_select.sql
var queryJobCommandTagsSelect string

var (
	insertJobMethod    = telemetry.NewMethod("db_connection", "insert_job")
	getJobMethod       = telemetry.NewMethod("db_connection", "get_job")
	getJobsMethod      = telemetry.NewMethod("db_connection", "get_jobs")
	getJobStatusMethod = telemetry.NewMethod("db_connection", "get_job_status")
	cancelJobMethod    = telemetry.NewMethod("db_connection", "cancel_job")
)

// jobStore keeps jobs: plugin.JobStore.
type jobStore struct {
	db *Database
}

var _ plugin.JobStore = (*jobStore)(nil)

func (s *jobStore) Insert(ctx context.Context, j *job.Job, commandID, clusterID string) error {

	defer insertJobMethod.RecordLatency(time.Now())
	insertJobMethod.CountRequest()

	// a sync job is never queued, so it's kept only once it has ended
	if j.IsSync && !j.Status.IsFinal() {
		err := fmt.Errorf("insert job %s: a sync job is stored only once it has ended, not while %d", j.ID, j.Status)
		insertJobMethod.LogAndCountError(err, "status_check")
		return err
	}

	sess, err := s.db.NewSessionContext(ctx, true)
	if err != nil {
		insertJobMethod.LogAndCountError(err, "new_session")
		return err
	}
	defer sess.Close()

	systemID, err := sess.InsertRow(queryJobInsert, clusterID, commandID, j.Status, j.ID, j.Name, j.Version, j.Description,
		j.Context.String(), j.Error, j.User, j.IsSync, j.StoreResultSync, j.CanceledBy)
	if err != nil {
		return err
	}

	// an async job waits in the queue for an agent to claim it
	if !j.IsSync {
		if _, err := sess.Exec(queryActiveJobInsert, systemID); err != nil {
			return err
		}
	}

	if err := insertSet(sess, queryJobTagsInsert, systemID, j.Tags.SliceAny()); err != nil {
		return err
	}
	if err := insertSet(sess, queryJobClusterTagsInsert, systemID, j.ClusterCriteria.SliceAny()); err != nil {
		return err
	}
	if err := insertSet(sess, queryJobCommandTagsInsert, systemID, j.CommandCriteria.SliceAny()); err != nil {
		return err
	}

	if err := sess.Commit(); err != nil {
		insertJobMethod.LogAndCountError(err, "commit")
		return err
	}

	j.SystemID = systemID
	insertJobMethod.CountSuccess()
	return nil

}

func (s *jobStore) Get(ctx context.Context, id string) (*job.Job, error) {

	defer getJobMethod.RecordLatency(time.Now())
	getJobMethod.CountRequest()

	sess, err := s.db.NewSessionContext(ctx, false)
	if err != nil {
		getJobMethod.LogAndCountError(err, "new_session")
		return nil, err
	}
	defer sess.Close()

	row, err := sess.QueryRow(queryJobSelect, id)
	if err != nil {
		return nil, err
	}

	r := &job.Job{Object: object.Object{ID: id}}
	var jobContext, jobAttributes string
	if err := row.Scan(&r.SystemID, &r.Status, &r.Name, &r.Version, &r.Description, &jobContext, &r.Error, &r.User, &r.IsSync,
		&r.CreatedAt, &r.UpdatedAt, &r.CommandID, &r.CommandName, &r.ClusterID, &r.ClusterName, &r.StoreResultSync,
		&r.CanceledBy, &jobAttributes); err != nil {
		return nil, notFound(err, `job`, id)
	}

	if err := readJobDetails(sess, r, jobContext, jobAttributes); err != nil {
		getJobMethod.LogAndCountError(err, "read_job_details")
		return nil, err
	}

	getJobMethod.CountSuccess()
	return r, nil

}

func (s *jobStore) GetStatus(ctx context.Context, id string) (*job.Job, error) {

	defer getJobStatusMethod.RecordLatency(time.Now())
	getJobStatusMethod.CountRequest()

	sess, err := s.db.NewSessionContext(ctx, false)
	if err != nil {
		getJobStatusMethod.LogAndCountError(err, "new_session")
		return nil, err
	}
	defer sess.Close()

	row, err := sess.QueryRow(queryJobStatusSelect, id)
	if err != nil {
		return nil, err
	}

	r := &job.Job{}
	if err := row.Scan(&r.Status, &r.Error, &r.UpdatedAt, &r.User); err != nil {
		err = notFound(err, `job`, id)
		getJobStatusMethod.LogAndCountError(err, "query")
		return nil, err
	}

	getJobStatusMethod.CountSuccess()
	return r, nil

}

func (s *jobStore) Cancel(ctx context.Context, id, user string) (bool, error) {

	defer cancelJobMethod.RecordLatency(time.Now())
	cancelJobMethod.CountRequest()

	sess, err := s.db.NewSessionContext(ctx, false)
	if err != nil {
		cancelJobMethod.LogAndCountError(err, "new_session")
		return false, err
	}
	defer sess.Close()

	rowsAffected, err := sess.Exec(queryJobCancelUpdate, id, user)
	if err != nil {
		return false, err
	}

	cancelJobMethod.CountSuccess()
	return rowsAffected > 0, nil

}

func (s *jobStore) List(ctx context.Context, q plugin.JobsQuery) (*plugin.JobsPage, error) {

	defer getJobsMethod.RecordLatency(time.Now())
	getJobsMethod.CountRequest()

	order := jobsOrders[q.OrderBy]
	if order == nil {
		order = jobsOrders[plugin.OrderBySubmitted]
	}

	// the cursor holds the last row's sort value and system id: $9 and $10, both null on the first page
	var afterID, afterValue any
	if q.Cursor != `` {
		c, err := decodeJobsCursor(q.Cursor, order)
		if err != nil {
			getJobsMethod.LogAndCountError(err, "cursor_decode")
			return nil, err
		}
		afterID, afterValue = c.ID, c.value
	}

	limit := q.Limit
	if limit <= 0 || limit > maxJobsPage {
		limit = maxJobsPage
	}

	sess, err := s.db.NewSessionContext(ctx, false)
	if err != nil {
		getJobsMethod.LogAndCountError(err, "new_session")
		return nil, err
	}
	defer sess.Close()

	// one extra row tells us whether there's a next page
	rows, err := sess.Query(order.query(q.Ascending), q.ID, q.Name, q.Version, q.User, q.Command, q.Cluster,
		intArray(q.Statuses), pq.Array(q.Tags), afterID, afterValue, limit+1)
	if err != nil {
		getJobsMethod.LogAndCountError(err, "query")
		return nil, err
	}
	defer rows.Close()

	jobs := make([]*job.Job, 0, limit+1)
	for rows.Next() {

		var jobContext, jobAttributes string
		r := &job.Job{}
		if err := rows.Scan(&r.SystemID, &r.ID, &r.Status, &r.Name, &r.Version, &r.Description, &jobContext, &r.Error,
			&r.User, &r.IsSync, &r.CreatedAt, &r.UpdatedAt, &r.CommandID, &r.CommandName, &r.ClusterID, &r.ClusterName,
			&r.StoreResultSync, &r.CanceledBy, &jobAttributes); err != nil {
			getJobsMethod.LogAndCountError(err, "scan")
			return nil, err
		}

		if err := readJobDetails(sess, r, jobContext, jobAttributes); err != nil {
			getJobsMethod.LogAndCountError(err, "read_job_details")
			return nil, err
		}

		jobs = append(jobs, r)

	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	page := &plugin.JobsPage{Jobs: jobs}
	if len(jobs) > limit {
		last := jobs[limit-1]
		page.Jobs, page.Next = jobs[:limit], encodeJobsCursor(order.value(last), last.SystemID)
	}

	getJobsMethod.CountSuccess()
	return page, nil

}

// insertSet inserts the rows of a set the job with this system id owns (its tags, say), one row each.
func insertSet(sess *Session, insertQuery string, systemID int64, items []any) error {

	if len(items) == 0 {
		return nil
	}

	query, args, err := prepareSliceQuery(insertQuery, `($1, $%d)`, items, systemID)
	if err != nil {
		return err
	}

	_, err = sess.Exec(query, args...)
	return err

}

// readJobDetails fills in what a job row doesn't hold directly: its context and attributes, stored
// as JSON, and its tags and criteria, stored in their own tables.
func readJobDetails(sess *Session, j *job.Job, jobContext, jobAttributes string) (err error) {

	if jobContext != `` {
		if err = json.Unmarshal([]byte(jobContext), &j.Context); err != nil {
			return err
		}
	}

	// attributes a plugin wrote that no longer parse are dropped, not fatal: the job is still listed
	if jobAttributes != `` && jobAttributes != `{}` {
		if json.Unmarshal([]byte(jobAttributes), &j.JobAttributes) != nil {
			j.JobAttributes = nil
		}
	}

	if j.Tags, err = sess.SelectSet(queryJobTagsSelect, j.SystemID); err != nil {
		return err
	}
	if j.ClusterCriteria, err = sess.SelectSet(queryJobClusterTagsSelect, j.SystemID); err != nil {
		return err
	}
	if j.CommandCriteria, err = sess.SelectSet(queryJobCommandTagsSelect, j.SystemID); err != nil {
		return err
	}

	return nil

}
