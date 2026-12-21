update clusters
set
    cluster_status_id = 3, -- DELETED
    updated_at = extract(epoch from now())::int
where
    cluster_status_id <> 3 and -- DELETED
    cluster_id <> all($1);
