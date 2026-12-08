# 🛡️ Ranger RBAC Plugin

The `ranger` rbac plugin checks the SQL queries that commands such as `trino` run against
[Apache Ranger](https://ranger.apache.org/) policies: before a query runs, heimdall parses it,
finds the catalogs, schemas and tables it touches and the action on each (`select`, `insert`, …),
and runs it only if the job's user may do all of them.

It checks queries, not calls to heimdall's API.

## ⚙️ Configuration

```yaml
rbacs:
  - name: lake                        # clusters refer to the rbac by this name
    plugin: ranger                    # or rbac.ranger
    context:
      service_name: trino             # the Ranger service whose policies apply
      sync_interval_in_minutes: 30    # optional, default 5
      client:                         # required
        endpoint: https://ranger.example.com
        username: heimdall
        password: secret              # redacted by `heimdall print`
      parser:                         # required
        type: trino                   # the only parser so far
        default_catalog: hive         # for table names without a catalog

clusters:
  - name: trino-prod
    rbacs: [lake]                     # every rbac listed must allow the query
```

An unknown or misspelled setting fails `heimdall validate`.

## 🔍 Behaviour

- At startup the plugin loads every enabled policy for `service_name` and every user with their
  groups. If Ranger can't be reached, heimdall doesn't start. `heimdall validate` never contacts
  Ranger.
- After that it syncs again every `sync_interval_in_minutes`. If a sync fails, the error is
  logged and the last policies stay in effect.
- A user Ranger doesn't know is denied.
- Deny policies win over allow policies. Without an allow policy for each table and action the
  query touches, the query is denied.
- Policies match catalog, schema and table names with `*` and `?` wildcards, and support excludes
  and exceptions.
