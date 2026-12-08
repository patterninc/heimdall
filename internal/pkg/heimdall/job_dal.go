package heimdall

import (
	"context"
	"errors"
	"fmt"

	"github.com/patterninc/heimdall/internal/pkg/database"
	jobStatus "github.com/patterninc/heimdall/pkg/object/job/status"
	"github.com/patterninc/heimdall/pkg/plugin"
)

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

func (h *Heimdall) getJobStatuses(context.Context, *database.Filter) (any, error) {
	return jobStatus.Names(), nil
}
