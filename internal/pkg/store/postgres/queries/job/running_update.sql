update jobs j
set
    job_status_id = 3, -- RUNNING
    job_error = '',
    job_attributes = coalesce(nullif($1::text, '')::jsonb, j.job_attributes),
    updated_at = extract(epoch from now())::int
from
    active_jobs aj
where
    j.system_job_id = $2 and
    j.job_status_id in (2, 3) and -- ACCEPTED, RUNNING
    aj.system_job_id = j.system_job_id and
    aj.agent_name = $3 and
    aj.routine_type_id = 1 -- RUN
;
