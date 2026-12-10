update commands
set
    command_status_id = 3, -- DELETED
    updated_at = extract(epoch from now())::int
where
    command_status_id <> 3 and -- DELETED
    command_id <> all($1);
