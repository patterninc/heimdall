delete from job_cluster_tags
where
    system_job_id in (
        select
            t.system_job_id
        from
            job_cluster_tags t
            join jobs j on j.system_job_id = t.system_job_id
        where
            j.system_job_id <= $1
            and j.job_status_id in (4, 5, 6, 8) -- FAILED, KILLED, SUCCEEDED, CANCELED
            and j.updated_at < $2
        limit
            100
    )
;
