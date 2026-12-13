with purged as (
    delete from commands c
    where
        c.command_status_id = 3 and -- DELETED
        c.updated_at < $1 and
        not exists (
            select
                1
            from
                jobs j
            where
                j.job_command_id = c.system_command_id
        )
    returning
        c.system_command_id
),
purged_tags as (
    delete from command_tags ct
    where
        ct.system_command_id in (
            select
                p.system_command_id
            from
                purged p
        )
)
delete from command_cluster_tags cct
where
    cct.system_command_id in (
        select
            p.system_command_id
        from
            purged p
    );
