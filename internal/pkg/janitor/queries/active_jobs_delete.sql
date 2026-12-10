delete from active_jobs
where
    system_job_id = $1 and
    agent_name = $2 and
    routine_type_id = 2 -- CLEANUP
;
