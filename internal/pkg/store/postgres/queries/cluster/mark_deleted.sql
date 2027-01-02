update clusters c
set
    cluster_status_id = 3, -- DELETED
    updated_at = extract(epoch from now())::int
where
    c.cluster_status_id = 2 and -- INACTIVE
    c.cluster_id <> all($1) and
    not exists (
        select
            1
        from
            active_jobs aj
            join jobs j on j.system_job_id = aj.system_job_id
        where
            j.job_cluster_id = c.system_cluster_id
    );
