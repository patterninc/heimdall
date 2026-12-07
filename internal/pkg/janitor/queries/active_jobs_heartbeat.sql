update active_jobs
set
    last_heartbeat = extract(epoch from now())::int
where
    system_job_id = $1
;
