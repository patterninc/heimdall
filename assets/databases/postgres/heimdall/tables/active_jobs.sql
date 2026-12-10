create table if not exists active_jobs
(
    system_job_id bigint not null,
    agent_name varchar(64) null,
    last_heartbeat int null,
    constraint _active_jobs_pk primary key (system_job_id)
);

alter table active_jobs add column if not exists routine_type_id smallint not null default 1;
alter table active_jobs add column if not exists attempt_count smallint not null default 0;
