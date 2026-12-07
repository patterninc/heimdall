insert into active_jobs
(
    system_job_id,
    agent_name,
    last_heartbeat,
    routine_type_id,
    attempts
)
values
    ($1, $2, extract(epoch from now())::int, 2, 1) -- CLEANUP
on conflict (system_job_id) do update
set
    agent_name = excluded.agent_name,
    last_heartbeat = excluded.last_heartbeat,
    routine_type_id = excluded.routine_type_id,
    attempts = case when active_jobs.routine_type_id = excluded.routine_type_id then active_jobs.attempts + 1 else 1 end
returning
    attempts
;
