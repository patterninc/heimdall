insert into active_jobs
(
    system_job_id,
    agent_name,
    last_heartbeat,
    routine_type_id,
    attempt_count
)
values
    ($1, $2, extract(epoch from now())::int, 2, 1) -- CLEANUP
on conflict (system_job_id) do update
set
    agent_name = excluded.agent_name,
    last_heartbeat = excluded.last_heartbeat,
    routine_type_id = excluded.routine_type_id,
    attempt_count = case when active_jobs.routine_type_id = excluded.routine_type_id then active_jobs.attempt_count + 1 else 1 end
where
    active_jobs.agent_name is null or
    active_jobs.last_heartbeat is null or
    active_jobs.last_heartbeat < extract(epoch from now())::int - $3
returning
    attempt_count
;
