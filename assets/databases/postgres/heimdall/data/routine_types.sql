insert into routine_types
(
    routine_type_id,
    routine_type_name
)
values
    (1, 'RUN'),
    (2, 'CLEANUP')
on conflict (routine_type_id) do update
set
    routine_type_name = excluded.routine_type_name
;
