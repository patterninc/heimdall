select
    j.system_job_id,
    j.job_id,
    j.job_status_id,
    j.job_name,
    j.job_version,
    j.job_description,
    j.job_context,
    j.job_error,
    j.username,
    j.is_sync,
    j.created_at,
    j.updated_at,
    cm.command_id,
    cm.command_name,
    cl.cluster_id,
    cl.cluster_name,
    j.store_result_sync,
    j.canceled_by,
    j.job_attributes
from
    jobs j
    left join commands cm on cm.system_command_id = j.job_command_id
    left join clusters cl on cl.system_cluster_id = j.job_cluster_id
where
    ($1 = '' or j.job_id like $1) and
    ($2 = '' or j.job_name like $2) and
    ($3 = '' or j.job_version like $3) and
    ($4 = '' or j.username like $4) and
    ($5 = '' or cm.command_name like $5) and
    ($6 = '' or cl.cluster_name like $6) and
    (cardinality($7::int[]) = 0 or j.job_status_id = any($7)) and
    not exists (
        select
            1
        from
            unnest($8::text[]) t(job_tag)
        where
            not exists (
                select
                    1
                from
                    job_tags jt
                where
                    jt.system_job_id = j.system_job_id and
                    jt.job_tag = t.job_tag
            )
    ) and
    (
        $9::bigint is null or
        {{ .Column }} {{ .Cmp }} $10::{{ .Type }} or
        ({{ .Column }} = $10::{{ .Type }} and j.system_job_id {{ .Cmp }} $9)
    )
order by
    {{ .Column }} {{ .Direction }},
    j.system_job_id {{ .Direction }}
limit
    $11
;
