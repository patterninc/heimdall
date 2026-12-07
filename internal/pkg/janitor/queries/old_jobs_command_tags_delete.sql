delete from job_command_tags
where
    system_job_id in (
        select
            t.system_job_id
        from
            job_command_tags t
            join jobs j on j.system_job_id = t.system_job_id
            join job_statuses js on js.job_status_id = j.job_status_id
        where
            j.system_job_id <= $1
            and js.job_status_name in ('FAILED', 'KILLED', 'SUCCEEDED', 'CANCELED')
            and j.updated_at < $2
        limit
            100
    )
;
