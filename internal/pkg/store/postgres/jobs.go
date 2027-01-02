package postgres

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"time"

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
	telemetryJobStoreInsert    = telemetryPackage.Method(`jobStoreInsert`)
	telemetryJobStoreGet       = telemetryPackage.Method(`jobStoreGet`)
	telemetryJobStoreGetStatus = telemetryPackage.Method(`jobStoreGetStatus`)
	telemetryJobStoreCancel    = telemetryPackage.Method(`jobStoreCancel`)
	telemetryJobStoreList      = telemetryPackage.Method(`jobStoreList`)
)

// jobStore keeps jobs: plugin.JobStore.
type jobStore struct {
	db *Database
}

var _ plugin.JobStore = (*jobStore)(nil)

func (s *jobStore) Insert(ctx context.Context, j *job.Job, commandID, clusterID string) error {

	defer telemetryJobStoreInsert.Latency(time.Now())

	// a sync job is never queued, so it's kept only once it has ended
	if j.IsSync && !j.Status.IsFinal() {
		err := fmt.Errorf("insert job %s: a sync job is stored only once it has ended, not while %d", j.ID, j.Status)
		telemetryJobStoreInsert.Error("status_check")
		return err
	}

	sess, err := s.db.NewSessionContext(ctx, true)
	if err != nil {
		telemetryJobStoreInsert.Error("new_session")
		return err
	}
	defer sess.Close()

	systemID, err := sess.InsertRow(queryJobInsert, clusterID, commandID, j.Status, j.ID, j.Name, j.Version, j.Description,
		j.Context.String(), jobError(j), j.User, j.IsSync, j.StoreResultSync, j.CanceledBy)
	if errors.Is(err, sql.ErrNoRows) {
		// the insert selects the command and cluster, and only active ones for an async job
		return fmt.Errorf("insert job %s: command %s and cluster %s: %w", j.ID, commandID, clusterID, plugin.ErrNotFound)
	}
	if err != nil {
		telemetryJobStoreInsert.Error("insert")
		return err
	}

	// an async job waits in the queue for an agent to claim it
	if !j.IsSync {
		if _, err := sess.Exec(queryActiveJobInsert, systemID); err != nil {
			telemetryJobStoreInsert.Error("insert_active_job")
			return err
		}
	}

	if err := insertSet(sess, queryJobTagsInsert, systemID, j.Tags.SliceAny()); err != nil {
		telemetryJobStoreInsert.Error("insert_tags")
		return err
	}
	if err := insertSet(sess, queryJobClusterTagsInsert, systemID, j.ClusterCriteria.SliceAny()); err != nil {
		telemetryJobStoreInsert.Error("insert_cluster_tags")
		return err
	}
	if err := insertSet(sess, queryJobCommandTagsInsert, systemID, j.CommandCriteria.SliceAny()); err != nil {
		telemetryJobStoreInsert.Error("insert_command_tags")
		return err
	}

	if err := sess.Commit(); err != nil {
		telemetryJobStoreInsert.Error("commit")
		return err
	}

	j.SystemID = systemID
	telemetryJobStoreInsert.Success()

	return nil

}

func (s *jobStore) Get(ctx context.Context, id string) (*job.Job, error) {

	defer telemetryJobStoreGet.Latency(time.Now())

	sess, err := s.db.NewSessionContext(ctx, false)
	if err != nil {
		telemetryJobStoreGet.Error("new_session")
		return nil, err
	}
	defer sess.Close()

	row, err := sess.QueryRow(queryJobSelect, id)
	if err != nil {
		telemetryJobStoreGet.Error("query")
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
		telemetryJobStoreGet.Error("read_job_details")
		return nil, err
	}

	telemetryJobStoreGet.Success()

	return r, nil

}

func (s *jobStore) GetStatus(ctx context.Context, id string) (*job.Job, error) {

	defer telemetryJobStoreGetStatus.Latency(time.Now())

	sess, err := s.db.NewSessionContext(ctx, false)
	if err != nil {
		telemetryJobStoreGetStatus.Error("new_session")
		return nil, err
	}
	defer sess.Close()

	row, err := sess.QueryRow(queryJobStatusSelect, id)
	if err != nil {
		telemetryJobStoreGetStatus.Error("query")
		return nil, err
	}

	r := &job.Job{}
	if err := row.Scan(&r.Status, &r.Error, &r.UpdatedAt, &r.User); err != nil {
		err = notFound(err, `job`, id)
		telemetryJobStoreGetStatus.Error("query")
		return nil, err
	}

	telemetryJobStoreGetStatus.Success()

	return r, nil

}

func (s *jobStore) Cancel(ctx context.Context, id, user string) (bool, error) {

	defer telemetryJobStoreCancel.Latency(time.Now())

	sess, err := s.db.NewSessionContext(ctx, false)
	if err != nil {
		telemetryJobStoreCancel.Error("new_session")
		return false, err
	}
	defer sess.Close()

	rowsAffected, err := sess.Exec(queryJobCancelUpdate, id, user)
	if err != nil {
		telemetryJobStoreCancel.Error("update")
		return false, err
	}

	telemetryJobStoreCancel.Success()

	return rowsAffected > 0, nil

}

func (s *jobStore) List(ctx context.Context, q plugin.JobsQuery) (*plugin.JobsPage, error) {

	defer telemetryJobStoreList.Latency(time.Now())

	order := jobsOrders[q.OrderBy]
	if order == nil {
		order = jobsOrders[plugin.OrderBySubmitted]
	}

	// the cursor holds the last row's sort value and system id: $9 and $10, both null on the first page
	var afterID, afterValue any
	if q.Cursor != `` {
		c, err := decodeJobsCursor(q.Cursor, order)
		if err != nil {
			telemetryJobStoreList.Error("cursor_decode")
			return nil, err
		}
		afterID, afterValue = c.ID, c.value
	}

	limit := q.Limit
	if limit <= 0 || limit > plugin.MaxJobsPage {
		limit = plugin.MaxJobsPage
	}

	sess, err := s.db.NewSessionContext(ctx, false)
	if err != nil {
		telemetryJobStoreList.Error("new_session")
		return nil, err
	}
	defer sess.Close()

	// one extra row tells us whether there's a next page
	rows, err := sess.Query(order.query(q.Ascending), q.ID, q.Name, q.Version, q.User, q.Command, q.Cluster,
		intArray(q.Statuses), pq.Array(q.Tags), afterID, afterValue, limit+1)
	if err != nil {
		telemetryJobStoreList.Error("query")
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
			telemetryJobStoreList.Error("scan")
			return nil, err
		}

		if err := readJobDetails(sess, r, jobContext, jobAttributes); err != nil {
			telemetryJobStoreList.Error("read_job_details")
			return nil, err
		}

		jobs = append(jobs, r)

	}
	if err := rows.Err(); err != nil {
		telemetryJobStoreList.Error("rows")
		return nil, err
	}

	page := &plugin.JobsPage{Jobs: jobs}
	if len(jobs) > limit {
		last := jobs[limit-1]
		page.Jobs, page.Next = jobs[:limit], encodeJobsCursor(order.value(last), last.SystemID)
	}

	telemetryJobStoreList.Success()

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
