delete from active_jobs
where
    system_job_id = $1 and
    agent_name = $2 and
    routine_type_id = 2 and -- CLEANUP
    exists (
        select
            1
        from
            jobs j
        where
            j.system_job_id = active_jobs.system_job_id and
            j.job_status_id in (4, 5, 6, 8) -- FAILED, KILLED, SUCCEEDED, CANCELED
    )
;
