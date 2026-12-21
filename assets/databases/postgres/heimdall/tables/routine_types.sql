create table if not exists routine_types
(
    routine_type_id smallint not null,
    routine_type_name varchar(32) not null,
    constraint _routine_types_pk primary key (routine_type_id),
    constraint _routine_types_routine_type_name unique (routine_type_name)
);
