select
    c.system_cluster_id,
    c.cluster_status_id,
    c.cluster_id,
    c.cluster_name,
    c.cluster_version,
    c.cluster_description,
    c.cluster_context,
    c.username,
    c.created_at,
    c.updated_at
from
    clusters c
where
    ($1 = '' or c.cluster_id like $1) and
    ($2 = '' or c.cluster_name like $2) and
    ($3 = '' or c.cluster_version like $3) and
    ($4 = '' or c.username like $4) and
    (cardinality($5::int[]) = 0 or c.cluster_status_id = any($5))
order by
    c.system_cluster_id desc
limit
    101
;
