select
    system_job_id
from
    jobs
where
    system_job_id = $1
for update
;
