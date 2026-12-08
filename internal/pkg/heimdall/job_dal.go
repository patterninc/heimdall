package heimdall

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/patterninc/heimdall/internal/pkg/database"
	"github.com/patterninc/heimdall/pkg/object/job"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// The tag queries and jobParseContextAndTags serve getAsyncJobs until the queue moves into the store.

//go:embed queries/job/tags_select.sql
var queryJobTagsSelect string

//go:embed queries/job/cluster_tags_select.sql
var queryJobClusterTagsSelect string

//go:embed queries/job/command_tags_select.sql
var queryJobCommandTagsSelect string

//go:embed queries/job/select_statuses.sql
var queryJobStatusesSelect string

var (
	ErrUnknownJobID  = fmt.Errorf(`unknown job_id`)
	ErrInvalidCursor = fmt.Errorf(`%w: invalid pagination cursor`, ErrBadRequest)
)

type jobRequest struct {
	ID   string `yaml:"id,omitempty" json:"id,omitempty"`
	File string `yaml:"file,omitempty" json:"file,omitempty"`
	User string `yaml:"user,omitempty" json:"user,omitempty"`
}

// unknownJob turns the store's ErrNotFound into the API's error for a job.
func unknownJob(err error) error {
	if errors.Is(err, plugin.ErrNotFound) {
		return ErrUnknownJobID
	}
	return err
}

func (h *Heimdall) getJob(ctx context.Context, j *jobRequest) (any, error) {
	r, err := h.store.Jobs.Get(ctx, j.ID)
	if err != nil {
		return nil, unknownJob(err)
	}
	return r, nil
}

func (h *Heimdall) getJobStatus(ctx context.Context, j *jobRequest) (any, error) {
	r, err := h.store.Jobs.GetStatus(ctx, j.ID)
	if err != nil {
		return nil, unknownJob(err)
	}
	return r, nil
}

func (h *Heimdall) getJobs(ctx context.Context, f *jobsFilter) (any, error) {

	q, ok := f.query()
	if !ok {
		return &resultset{}, nil
	}

	page, err := h.store.Jobs.List(ctx, q)
	if errors.Is(err, plugin.ErrInvalidCursor) {
		return nil, ErrInvalidCursor
	}
	if err != nil {
		return nil, err
	}

	return &resultset{Data: page.Jobs, HasMore: page.Next != ``, NextCursor: page.Next}, nil

}

func jobParseContextAndTags(j *job.Job, jobContext string, sess *database.Session) (err error) {

	// ...and add job context
	if jobContext != `` {
		if err = json.Unmarshal([]byte(jobContext), &j.Context); err != nil {
			return err
		}
	}

	// let's add tags
	if j.Tags, err = sess.SelectSet(queryJobTagsSelect, j.SystemID); err != nil {
		return err
	}

	// let's add cluster criteria
	if j.ClusterCriteria, err = sess.SelectSet(queryJobClusterTagsSelect, j.SystemID); err != nil {
		return err
	}

	// let's add command criteria
	if j.CommandCriteria, err = sess.SelectSet(queryJobCommandTagsSelect, j.SystemID); err != nil {
		return err
	}

	return nil

}

func (h *Heimdall) getJobStatuses(ctx context.Context, _ *database.Filter) (any, error) {

	return database.GetSlice(h.Database, queryJobStatusesSelect)

}
