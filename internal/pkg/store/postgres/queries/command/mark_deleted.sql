update commands c
set
    command_status_id = 3, -- DELETED
    updated_at = extract(epoch from now())::int
where
    c.command_status_id = 2 and -- INACTIVE
    c.command_id <> all($1) and
    not exists (
        select
            1
        from
            active_jobs aj
            join jobs j on j.system_job_id = aj.system_job_id
        where
            j.job_command_id = c.system_command_id
    );
