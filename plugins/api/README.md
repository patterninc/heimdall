# 🧩 API Plugins

API plugins add HTTP endpoints to heimdall's server, each mounted at the `path` its `api:` entry
names. These two are compiled into heimdall, so they need no `plugin_directory`; to write your own,
see [plugins/README.md](../README.md).

> [!IMPORTANT]
> Don't add a `plugins/api/health/` or `plugins/api/proxy/` directory. `make go-plugins` builds a
> `.so` from every `plugins/<kind>/<name>/` directory, and a `.so` of a compiled-in plugin replaces
> it at startup. See "Shipping a plugin" in [plugins/README.md](../README.md).

## 🩺 health

The `health` api plugin answers a load balancer's health check: heimdall is up, and its store's
database answers a query.

### ⚙️ Configuration

```yaml
api:
  - name: health
    path: /health
    plugin: health              # or api.health
    context:                    # optional: these are the defaults
      query: select 1 from cluster_statuses
      response: '{"status":"ok"}'
```

### 🔍 Behaviour

- `GET` or `HEAD` runs `query` on the store's database. When the first column of its first row is
  `1`, the answer is 200 with `response` (as `application/json` when it's JSON, plain text
  otherwise).
- Anything else (the database is down, the query fails, returns no rows, or returns something other
  than 1, or takes more than 2 seconds) is 503 with `{"status":"error"}`. The reason is never sent,
  since a health check is usually anonymous; it's counted in
  `heimdall_method_counter_errors_total{package="api/health"}` (`query`, `not_one`).
- Other methods get 405.
- It needs a SQL store (PostgreSQL ships with heimdall); with any other, startup fails.

## 🔀 proxy

The `proxy` api plugin passes the requests under its path to another HTTP server. It puts
heimdall's metrics on the API port, for setups that can only scrape one port, and serves the web
UI: an entry at `path: /` with `target: http://127.0.0.1:3000` gets every request no other route
takes and passes it to the Next.js server.

### ⚙️ Configuration

```yaml
api:
  - name: metrics
    path: /metrics              # where heimdall mounts it; a trailing / mounts the whole subtree
    plugin: proxy               # or api.proxy
    context:
      target: http://localhost:9091   # required: an absolute http or https URL
```

### 🔍 Behaviour

- A request keeps its method, path, query and body: `GET /metrics?x=1` goes to
  `http://localhost:9091/metrics?x=1`. A target with a path prefixes it: `target: http://host/base`
  sends `/metrics` to `/base/metrics`.
- `X-Forwarded-For`, `-Host` and `-Proto` are set, and heimdall sets `X-Heimdall-User`, `-Groups`
  and `-Version` to the caller it identified (see [plugins/README.md](../README.md)); every other
  header, credentials included, is passed as the client sent it. Point it only at servers you
  trust with them.
- Heimdall's rules apply before the proxy sees a request: anonymous callers may only `GET` and
  `HEAD`, and the request is measured as `heimdall_api_extension_*{name="metrics"}`.
- A target that is down answers 502.
