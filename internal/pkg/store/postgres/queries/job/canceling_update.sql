update jobs
set
    job_status_id = 7, -- CANCELING
    job_error = left($1::text, 1024),
    job_attributes = coalesce(nullif($2::text, '')::jsonb, job_attributes),
    updated_at = extract(epoch from now())::int
where
    system_job_id = $3 and
    job_status_id not in (4, 5, 6, 8) -- FAILED, KILLED, SUCCEEDED, CANCELED
;
