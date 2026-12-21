package janitor

import (
	"context"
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
