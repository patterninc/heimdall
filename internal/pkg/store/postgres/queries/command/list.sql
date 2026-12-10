select
    c.system_command_id,
    c.command_status_id,
    c.command_id,
    c.command_name,
    c.command_version,
    c.command_plugin,
    c.command_description,
    c.command_context,
    c.username,
    c.is_sync,
    c.created_at,
    c.updated_at
from
    commands c
where
    ($1 = '' or c.command_id like $1) and
    ($2 = '' or c.command_name like $2) and
    ($3 = '' or c.command_version like $3) and
    ($4 = '' or c.username like $4) and
    ($5 = '' or c.command_plugin like $5) and
    (cardinality($6::int[]) = 0 or c.command_status_id = any($6))
order by
    c.system_command_id desc
limit
    101
;
