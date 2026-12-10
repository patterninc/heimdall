delete from jobs
where
    system_job_id in (
        select
            j.system_job_id
        from
            jobs j
        where
            j.system_job_id <= $1 and
            j.job_status_id in (4, 5, 6, 8) and -- FAILED, KILLED, SUCCEEDED, CANCELED
            j.updated_at < $2
        limit
            100
    )
;
