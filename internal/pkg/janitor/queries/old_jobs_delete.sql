delete from jobs
where
    system_job_id in (
        select
            j.system_job_id
        from
            jobs j
            join job_statuses js on js.job_status_id = j.job_status_id
        where
            j.system_job_id <= $1
            and js.job_status_name in ('FAILED', 'KILLED', 'SUCCEEDED', 'CANCELED')
            and j.updated_at < $2
        limit
            100
    )
;
