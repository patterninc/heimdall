update active_jobs
set
    agent_name = null
where
    system_job_id = $1 and
    agent_name = $2 and
    routine_type_id = 1 -- RUN
;
