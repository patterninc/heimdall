# Heimdall

**Heimdall** is a lightweight, pluggable data orchestration and job execution platform that abstracts complex data infrastructure from clients while offering a secure and consistent API for submitting and managing jobs.

Originally inspired by [Netflix Genie](https://github.com/Netflix/genie), Heimdall extends the architecture to support:

* 🔌 **Pluggable commands**
* ⚙️ **Job queuing**
* 📡 **Synchronous and asynchronous execution**

---

## ✨ Key Features

* 🔁 **Sync & Async Job Execution**
* 🧩 **Plugin-Based Execution Framework**: Shell, Glue, Snowflake, Spark, Trino, DynamoDB, and Ping
* 📬 **REST API** for programmatic access
* 🌍 **Web UI** for visual management
* 🔐 **Secure orchestration without credential leakage**
* 🧠 **Dynamic routing based on command / cluster criteria**
* 📦 **Configurable or self-registering clusters**
* 🩺 **Cluster health checks** with per-plugin probes and configurable timeout

---

## 🖥️ UI + API Access

Heimdall includes a web interface running alongside the API.

* **API**: `http://localhost:9090/api/v1`
* **Web UI**: `http://localhost:9090/ui`

To work on the web UI with a dev server, see [`web/README.md`](web/README.md).

---

## 🚀 Getting Started

### 1. Clone the Repository

```bash
git clone git@github.com:patterninc/heimdall.git
cd heimdall
```

### 2. Start Heimdall

Ensure you have Docker or a compatible alternative installed.

```bash
make docker-up
```

This starts:

* The Heimdall server on port `9090`
* The database and other dependencies

### 3. Submit a Test Job (Example: Ping Plugin)

```bash
curl -X POST -H "X-Heimdall-User: test_user" -H "Content-Type: application/json" \
     -d '{
           "name": "ping-test",
           "version": "0.0.1",
           "context": {},
           "command_criteria": ["type:ping"],
           "cluster_criteria": ["type:localhost"]
         }' \
     http://127.0.0.1:9090/api/v1/job
```

### 4. Monitor the Job

Use the UI (`http://127.0.0.1:9090/`) or the following endpoints:

```bash
# Job status
GET /api/v1/job/<job_id>

# Job stdout
GET /api/v1/job/<job_id>/stdout

# Job stderr
GET /api/v1/job/<job_id>/stderr

# Job result (owner or admins, once the job has succeeded)
GET /api/v1/job/<job_id>/result

# First 100 rows of the result: {"columns": [...], "data": [...], "truncated": true|false}
GET /api/v1/job/<job_id>/result?limit=100
```

`limit` is a whole number from 1 to 1000. `truncated` is true when more rows follow the ones
returned. Without `limit`, the whole result file is returned.

---

## 🛠️ Building from Source

`make` compiles the Go binaries + plugins and builds the web UI. It builds **what you ask for** or everything if no parameters are passed:

```bash
make exe plugins    # build Go binaries (cmd/*) + plugins (plugins/<kind>/<name> -> dist/plugins/<kind>/<name>.so)
make web            # build the Next.js web UI
make test           # run all tests: the Go test suites and the web tests (pnpm test)
make clean all test # build everything and run the unit tests
make test-stack     # integration, e2e and smoke tests against the Docker stack (CI's stack job)
```

CI runs the jobs in [`.github/workflows/build.yml`](.github/workflows/build.yml): Go checks and staticcheck, Go tests with the coverage ratchet, web lint and coverage, and `make test-stack`.

---

## 🚀 Running heimdall commands

```bash
heimdall validate -conf /path/to/config.yaml # validates syntax of the passed config file
heimdall print -conf /path/to/config.yaml    # validates and prints heimdall config file
heimdall server -conf /path/to/config.yaml   # runs heimdall server
```

---

## 🔌 Supported Plugins

Heimdall supports a growing set of pluggable command types:

| Plugin        | Description                            | Execution Mode |
| -----------   | -------------------------------------- | -------------- |
| `ping`        | [Basic plugin used for testing](https://github.com/patterninc/heimdall/blob/main/plugins/command/ping/README.md)          | Sync or Async  |
| `shell`       | [Shell command execution](https://github.com/patterninc/heimdall/blob/main/plugins/command/shell/README.md)                | Sync or Async  |
| `glue`        | [Pulling Iceberg table metadata](https://github.com/patterninc/heimdall/blob/main/plugins/command/glue/README.md)         | Sync or Async  |
| `dynamo`      | [DynamoDB read operation](https://github.com/patterninc/heimdall/blob/main/plugins/command/dynamo/README.md)                | Sync or Async  |
| `snowflake`   | [Query execution in Snowflake](https://github.com/patterninc/heimdall/blob/main/plugins/command/snowflake/README.md)           | Async          |
| `spark`       | [SparkSQL query execution on EMR on EKS](https://github.com/patterninc/heimdall/blob/main/plugins/command/spark/README.md) | Async          |
| `sparkeks`    | [SparkSQL query execution on EKS](https://github.com/patterninc/heimdall/blob/main/plugins/command/sparkeks/README.md) | Async          |
| `trino`       | [Query execution in Trino](https://github.com/patterninc/heimdall/blob/main/plugins/command/trino/README.md) | Async          |
| `clickhouse`  | [Query execution in Clickhouse](https://github.com/patterninc/heimdall/blob/main/plugins/command/clickhouse/README.md) | Sync          |
| `ecs fargate` | [Task Deployment in ECS Fargate](https://github.com/patterninc/heimdall/blob/main/plugins/command/ecs/README.md) | Async |
| `postgres`    | [PostgreSQL query execution](https://github.com/patterninc/heimdall/blob/main/plugins/command/postgres/README.md) | Sync or Async  |
| `starrocks`    | [Starrocks query execution](https://github.com/patterninc/heimdall/blob/main/plugins/command/starrocks/README.md) | Sync or Async  |

Api plugins add HTTP endpoints to heimdall's server, each mounted at the path its `api:` entry names. These two are compiled into heimdall:

| Plugin   | Description |
| -------- | ----------- |
| `health` | [Health check for load balancers: heimdall is up and its database answers](plugins/api/README.md#-health) |
| `proxy`  | [Passes requests to another server, e.g. `/metrics` on the API port, or the web UI at `/`](plugins/api/README.md#-proxy) |

```yaml
api:
  - name: health
    path: /health
    plugin: health
  - name: metrics
    path: /metrics
    plugin: proxy
    context:
      target: http://localhost:9091
  - name: web
    path: /
    plugin: proxy
    context:
      target: http://127.0.0.1:3000
```

An entry at `path: /` gets every request no other route takes. That's how the web UI is served: the `web` entry passes those requests to the Next.js server. Without an entry at `/`, heimdall serves no UI and such requests get 404.

To write your own plugin, or compile plugins into your own heimdall build, see [plugins/README.md](plugins/README.md).

---

## 🧬 Core Concepts

### **Command**

Defines a reusable unit of work with associated tags and plugin logic.

### **Cluster**

An execution environment abstracted from its physical form. It can represent localhost, EMR, Kubernetes, a DB, a piece of your infrastructure that has context and a name, etc.

### **Job**

The orchestration request. It combines:

* Command criteria
* Cluster criteria
* Execution context

Heimdall dynamically selects the best command-cluster pair based on these criteria.

---

## ⚙️ Configuration

Commands and clusters are defined only in the config file (see [local.yaml](https://github.com/patterninc/heimdall/blob/main/configs/local.yaml)). The API reads them but can't create or change a definition.

### Command and cluster status

A command or cluster is `active` or `inactive`. Only active ones get jobs and health probes.

* **The config sets the starting status.** `status:` (default `active`) applies when an entry first appears in the config. After that, the status belongs to the database: an admin changes it with `PUT /api/v1/command/<id>/status` or `PUT /api/v1/cluster/<id>/status` (see [Who may do what](#who-may-do-what)), and it survives restarts and deploys. Editing `status:` in the config doesn't change an entry that already exists.
* **Changes take effect within 5 seconds** on every heimdall instance: each one refreshes its copy of the statuses that often.
* **Setting `inactive` drains.** New jobs stop going to the command or cluster; jobs already accepted run to the end.
* **An entry removed from the config becomes `deleted`** at the next start if it's `inactive` and none of its jobs are queued or running. Otherwise it stays as it is, heimdall logs a warning, and the next start checks again. So set an entry `inactive` and let its jobs finish before you deploy a config without it.
* **A `deleted` entry** is still listed, gets no jobs, and its status can't be changed (409). Put it back in the config and it returns with its configured status. One that no job refers to is removed for good an hour after it was deleted.

### Metrics

heimdall serves Prometheus metrics at `/metrics` on a port of its own, apart from the API, so a scrape never goes through the API's auth and the port can be firewalled to your Prometheus hosts:

```yaml
metrics:
  address: :9091   # the default; host:port, e.g. 127.0.0.1:9091 to listen on loopback only
```

To also serve them on the API port, mount the [`proxy`](plugins/api/README.md#-proxy) api plugin at `/metrics`.

Every metric is named `heimdall_...`. Latencies are histograms in microseconds; each also has success and error counters, the outcome in a `tag` or `error` label. Among them:

* `heimdall_job_*`: every job run, by `command` and `cluster`, from 100ms to 3h buckets. Canceled jobs count as a success tagged `canceled`, not an error.
* `heimdall_job_cleanup_*`: the janitor's cleanup of each finished job, by `command` and `cluster`.
* `heimdall_method_*`: everything else, by `package` and `method`: API requests (errors by HTTP status), caller identification, store queries, rbac checks and Ranger syncs.
* `heimdall_ranger_users`, `heimdall_ranger_policies` and `heimdall_ranger_last_sync_timestamp_seconds`, by Ranger `service`: alert when the last sync is older than a few sync intervals.
* `heimdall_api_extension_*`: requests to each api plugin, by its `name`, tagged with the status (5xx as errors).
* `heimdall_ranger_request_*` and `heimdall_ranger_batch_request_*`: calls to Ranger, by `service`. An `INVALID_INPUT_DATA` answer is a success tagged `invalid_input`.

---

## 🔁 Command & Cluster Matching Logic

1. **Commands**: Must be active and match all tags in `command_criteria`.
2. **Compatible Clusters**: Must be active and match the command’s own `cluster_tags`.
3. **Final Selection**:

   * Filters clusters using the job’s `cluster_criteria`.
   * If multiple pairs match, the selector plugin picks one: by default `random`, uniformly. A `selector:` section names another, for example one that sends a share of traffic to a new cluster version (see [plugins/selector/README.md](plugins/selector/README.md)).
   * If no match, the job fails with a detailed error.

---

## 🔐 Security by Design

Heimdall removes the need for:

* Embedding credentials in user environments
* Direct user and services access to infrastructure

It centralizes execution logic, logging, and auditing—all accessible via API or UI.

Commands may also restrict invocation via `allowed_callers` — a list of anchored regex patterns matched against the caller's user name. Omitted/empty means open; non-matching callers are rejected at submit.

### Who may do what

The identity plugin (`identity:`) says who each caller is: a user name and, optionally, their groups. A caller it can't identify is anonymous: it can read, but every write gets 401.

| Action | Who may do it |
| ------ | ------------- |
| Submit a job | any identified caller (and `allowed_callers`, if the command sets it) |
| Read a job's result | the job's owner, or an admin listed in the config |
| Cancel a job | the job's owner, or an admin |
| Set a command's or cluster's status | an admin |

Anyone else gets 403. Admins are named in the config, by user name, by group, or both:

```yaml
admins:
  users: [oncall@example.com]
  groups: [heimdall-admins]
```

* **Without an `admins:` section, every identified caller is an admin**, except that only a job's owner can read its result. That suits a small team behind an authenticating proxy that only lets its own people in. A bare `admins:` line counts as no section.
* **With the section, only the callers it lists are admins**, even if both lists are empty (`admins: {}` means nobody).
* Startup logs which of the two applies, as a warning when there's no section.

API paths must use the default percent-encoding. A path encoded where it needn't be (`/api/v1/%63ommand/...`) gets 400, so it can't slip past a proxy rule written for the plain path.

Only admins see a command's or cluster's `context`: everyone else gets the same command or cluster without it.

Command, cluster, and job `context` keys `password`, `private_key`, `secret` and `token`, and any key ending in `_password`, `_token`, `_secret` or `_key` (`db_password`, `api_key`), are redacted in API responses and `heimdall print`, in any case. Extra names can be added via `sensitive_context_keys`.

---

## 📦 API Overview

| Endpoint                          | Description                    |
| --------------------------------- | ------------------------------ |
| `POST /api/v1/job`                | Submit a job                   |
| `GET /api/v1/job/<id>`            | Get job details                |
| `GET /api/v1/job/<id>/status`     | Check job status               |
| `POST /api/v1/job/<id>/cancel`    | Cancel an async job (owner or admins) |
| `GET /api/v1/job/<id>/stdout`     | Get stdout for a completed job |
| `GET /api/v1/job/<id>/stderr`     | Get stderr for a completed job |
| `GET /api/v1/job/<id>/result`     | Get job's result (owner or admins); `?limit=N` (1–1000) returns the first N rows and `truncated` |
| `GET /api/v1/jobs`                | Get list of jobs               |
| `GET /api/v1/command/<id>`        | Get command details            |
| `GET /api/v1/command/<id>/status` | Check command status           |
| `PUT /api/v1/command/<id>/status` | Set command status (admins)    |
| `GET /api/v1/commands`            | List configured commands       |
| `GET /api/v1/cluster/<id>`        | Get cluster details            |
| `GET /api/v1/cluster/<id>/status` | Check cluster status           |
| `PUT /api/v1/cluster/<id>/status` | Set cluster status (admins)    |
| `GET /api/v1/clusters`            | List configured clusters       |
| `GET /api/v1/clusters/health`     | Health check all opted-in clusters |
| `GET /api/v1/cluster/<id>/health` | Health check a single cluster  |

Errors come back as JSON (`{"error": "..."}`). An unknown path returns 404; a known path called with the wrong method returns 405, with an `Allow` header listing the methods it takes.


---

## 🩺 Cluster Health Checks

Opt any cluster into health probing by setting `health_check: true` in its config. Each plugin performs a lightweight connectivity check against its backend (see the Health Check column in the plugins table above).

Configure the global probe timeout (default 30s):

```yaml
health_check:
  timeout_seconds: 10
```

`GET /api/v1/clusters/health` returns 200 if all probes pass, 503 if any fail. `status` per check: `ok`, `error`, or `unchecked`. Failing or misconfigured health checks have no effect on job execution or startup.

---

## Config-Driven Job Attributes (For Static or Runtime generated metadata)

Surface extra links or text on a job in the UI with minimal change in plugin code - by declaring `attributes` on a cluster. Each attribute is a template that Heimdall renders after the job runs and stores in the job's `job_attributes`, which the UI then displays. Check local.yaml for the example.

Each entry is `label → { kind, value }`:

- **`kind`** tells the UI how to render `value`: `link` (clickable hyperlink) or `text`.
- **`value`** is a Go [`text/template`](https://pkg.go.dev/text/template) rendered over four namespaces:
  - `.Job` — the job object (e.g. `.Job.ID`)
  - `.Command` / `.Cluster` — the matched command's and cluster's `context` maps
  - `.Outputs` — runtime values published by the plugin during execution

Static attributes (built only from `.Job`, `.Command`, `.Cluster`) need no plugin changes. For runtime-discovered values, a plugin publishes to the outputs channel with a single call - for example,

```go
job.SetOutput("some_runtime_metadata", value)
```
---

## 👥 Credits

**Heimdall** was created at **Pattern, Inc** by Stan Babourine, with contributions from Will Graham, Gaurav Warale and Josh Diaz.
