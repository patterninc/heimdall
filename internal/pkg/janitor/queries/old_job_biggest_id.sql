select
    j.system_job_id
from
    jobs j
where
    j.job_status_id in (4, 5, 6, 8) -- FAILED, KILLED, SUCCEEDED, CANCELED
    and j.updated_at < $1
order by
    j.system_job_id desc
limit
    1
;
