update jobs
set
    job_status_id = 3, -- RUNNING
    job_error = '',
    job_attributes = coalesce(nullif($1::text, '')::jsonb, job_attributes),
    updated_at = extract(epoch from now())::int
where
    system_job_id = $2 and
    job_status_id in (2, 3) -- ACCEPTED, RUNNING
;
