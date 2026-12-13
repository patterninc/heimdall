with purged as (
    delete from clusters c
    where
        c.cluster_status_id = 3 and -- DELETED
        c.updated_at < $1 and
        not exists (
            select
                1
            from
                jobs j
            where
                j.job_cluster_id = c.system_cluster_id
        )
    returning
        c.system_cluster_id
)
delete from cluster_tags ct
where
    ct.system_cluster_id in (
        select
            p.system_cluster_id
        from
            purged p
    );
