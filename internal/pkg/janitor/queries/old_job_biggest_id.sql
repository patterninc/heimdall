select
    j.system_job_id
from
    jobs j
    join job_statuses js on js.job_status_id = j.job_status_id
where
    js.job_status_name in ('FAILED', 'KILLED', 'SUCCEEDED', 'CANCELED')
    and j.updated_at < $1
order by
    j.system_job_id desc
limit
    1
;
