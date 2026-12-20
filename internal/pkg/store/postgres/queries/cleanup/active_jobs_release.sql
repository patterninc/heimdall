update active_jobs
set
    agent_name = null
where
    system_job_id = $1
;
