update jobs
set
    job_status_id = 4, -- FAILED
    job_error = 'awol: job is stale, marking failed',
    updated_at = extract(epoch from now())::int
where
    system_job_id = $1 and
    job_status_id in (1, 2, 3) and -- NEW, ACCEPTED, RUNNING
    exists (
        select
            1
        from
            active_jobs aj
        where
            aj.system_job_id = jobs.system_job_id and
            aj.agent_name = $2 and
            aj.routine_type_id = 2 -- CLEANUP
    )
;
