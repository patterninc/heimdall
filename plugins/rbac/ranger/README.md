# 🛡️ Ranger RBAC Plugin

The `ranger` rbac plugin checks the SQL queries that commands such as `trino` run against
[Apache Ranger](https://ranger.apache.org/) policies: before a query runs, heimdall parses it,
finds the catalogs, schemas and tables it touches and the action on each (`select`, `insert`, …),
and checks that the job's user may do all of them. What a denial does is the cluster's choice
(`on_deny`, below): with the default, `warn`, the query still runs and the job's stderr says what
was denied; only `block` refuses it. Adding Ranger alone doesn't enforce anything.

It checks queries, not calls to heimdall's API.

## ⚙️ Configuration

```yaml
rbac:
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
    rbac:
      - name: lake
        on_deny: block                # warn (the default) runs the query and warns in its stderr
```

`on_deny` is the cluster's choice, per rbac: start with `warn` to see in jobs' stderr what would
be denied, then switch to `block`. Under `block`, a query the parser can't handle is refused too.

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
