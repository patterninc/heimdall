package postgres

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"time"

	"github.com/hladush/go-telemetry/pkg/telemetry"
	"github.com/lib/pq"

	"github.com/patterninc/heimdall/pkg/object/job"
	jobStatus "github.com/patterninc/heimdall/pkg/object/job/status"
)

//go:embed queries/job/active_select.sql
var queryActiveJobSelect string

//go:embed queries/job/status_batch_update.sql
var queryJobStatusBatchUpdate string

//go:embed queries/job/status_update.sql
var queryJobStatusUpdate string

//go:embed queries/job/active_delete.sql
var queryActiveJobDelete string

//go:embed queries/job/active_keepalive.sql
var queryActiveJobKeepalive string

var (
	getAsyncJobsMethod         = telemetry.NewMethod("db_connection", "get_async_jobs")
	updateAsyncJobStatusMethod = telemetry.NewMethod("db_connection", "update_async_job_status")
)

func (s *jobStore) Claim(ctx context.Context, agent string, limit int) ([]*job.Job, error) {

	defer getAsyncJobsMethod.RecordLatency(time.Now())
	getAsyncJobsMethod.CountRequest()

	sess, err := s.db.NewSessionContext(ctx, true)
	if err != nil {
		getAsyncJobsMethod.LogAndCountError(err, "new_session")
		return nil, err
	}
	defer sess.Close()

	rows, err := sess.Query(queryActiveJobSelect, limit, agent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type claimed struct {
		j       *job.Job
		context string
	}

	var batch []claimed
	for rows.Next() {
		c := claimed{j: &job.Job{}}
		j := c.j
		if err := rows.Scan(&j.SystemID, &j.CommandID, &j.ClusterID, &j.Status, &j.ID, &j.Name,
			&j.Version, &j.Description, &c.context, &j.User, &j.IsSync, &j.CreatedAt, &j.UpdatedAt, &j.StoreResultSync); err != nil {
			return nil, err
		}
		batch = append(batch, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()

	result := make([]*job.Job, 0, len(batch))
	var accepted []int64
	for _, c := range batch {
		if err := readJobDetails(sess, c.j, c.context, ``); err != nil {
			return nil, err
		}
		result = append(result, c.j)
		// a RUNNING job was released by the janitor for another agent to resume: it stays RUNNING
		if c.j.Status != jobStatus.Running {
			accepted = append(accepted, c.j.SystemID)
		}
	}

	if len(accepted) > 0 {
		if _, err := sess.Exec(queryJobStatusBatchUpdate, jobStatus.Accepted, pq.Array(accepted)); err != nil {
			return nil, err
		}
	}

	if err := sess.Commit(); err != nil {
		getAsyncJobsMethod.LogAndCountError(err, "commit")
		return nil, err
	}

	getAsyncJobsMethod.CountSuccess()
	return result, nil

}

func (s *jobStore) SetRunning(ctx context.Context, j *job.Job) error {

	sess, err := s.db.NewSessionContext(ctx, false)
	if err != nil {
		return err
	}
	defer sess.Close()

	_, err = sess.Exec(queryJobStatusUpdate, jobStatus.Running, ``, attributesJSON(j), j.SystemID)
	return err

}

func (s *jobStore) Finish(ctx context.Context, j *job.Job) error {

	defer updateAsyncJobStatusMethod.RecordLatency(time.Now())
	updateAsyncJobStatusMethod.CountRequest()

	// a job leaves the queue only when it's final; a canceling one stays, released, for the
	// janitor to run its plugin's Cleanup and end it CANCELED
	var queueQuery string
	switch {
	case j.Status.IsFinal():
		queueQuery = queryActiveJobDelete
	case j.Status == jobStatus.Canceling:
		queueQuery = queryActiveJobsRelease
	default:
		err := fmt.Errorf("finish job %d: status %d is neither final nor CANCELING", j.SystemID, j.Status)
		updateAsyncJobStatusMethod.LogAndCountError(err, "status_check")
		return err
	}

	sess, err := s.db.NewSessionContext(ctx, true)
	if err != nil {
		updateAsyncJobStatusMethod.LogAndCountError(err, "new_session")
		return err
	}
	defer sess.Close()

	if _, err := sess.Exec(queryJobStatusUpdate, j.Status, j.Error, attributesJSON(j), j.SystemID); err != nil {
		updateAsyncJobStatusMethod.LogAndCountError(err, "status_update")
		return err
	}

	if _, err := sess.Exec(queueQuery, j.SystemID); err != nil {
		updateAsyncJobStatusMethod.LogAndCountError(err, "queue_update")
		return err
	}

	if err := sess.Commit(); err != nil {
		updateAsyncJobStatusMethod.LogAndCountError(err, "commit")
		return err
	}

	updateAsyncJobStatusMethod.CountSuccess()
	return nil

}

func (s *jobStore) Keepalive(ctx context.Context, systemJobID int64, agent string) error {

	sess, err := s.db.NewSessionContext(ctx, false)
	if err != nil {
		return err
	}
	defer sess.Close()

	_, err = sess.Exec(queryActiveJobKeepalive, systemJobID, agent)
	return err

}

// attributesJSON is j's attributes for the status update: empty keeps the ones already stored.
func attributesJSON(j *job.Job) string {
	if len(j.JobAttributes) == 0 {
		return ``
	}
	data, err := json.Marshal(j.JobAttributes)
	if err != nil {
		return ``
	}
	return string(data)
}
