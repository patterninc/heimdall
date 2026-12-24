package janitor

import (
	"context"
	"errors"
	"time"
)

// cleanupFinishedJobs deletes finished jobs that haven't changed for finished_job_retention_days.
// Zero or less keeps them forever.
func (j *Janitor) cleanupFinishedJobs() error {
	if j.FinishedJobRetentionDays <= 0 {
		return nil
	}
	return j.jobs.DeleteFinished(context.Background(), time.Now().AddDate(0, 0, -j.FinishedJobRetentionDays))
}

// purgeDeletedCatalog deletes the commands and clusters that have been DELETED for deletedGrace and
// that no job refers to. It tries every store and returns their errors joined.
func (j *Janitor) purgeDeletedCatalog() error {
	before := time.Now().Add(-deletedGrace)
	var errs []error
	for _, s := range j.catalogs {
		errs = append(errs, s.PurgeDeleted(context.Background(), before))
	}
	return errors.Join(errs...)
}
