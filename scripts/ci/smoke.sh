#!/usr/bin/env bash
# Smoke test against a running docker compose stack (make docker-up).
# Uses the ping command and localhost cluster from configs/local.yaml.
# Checks current behavior only; it is not a spec.
set -euo pipefail

BASE_URL="${BASE_URL:-http://localhost:9090}"
API="${BASE_URL}/api/v1"
USER_HEADER="X-Heimdall-User: ci@heimdall"
STARTUP_TIMEOUT="${STARTUP_TIMEOUT:-180}"  # make docker-up already waits on the healthcheck; this covers runs without it
JOB_TIMEOUT="${JOB_TIMEOUT:-90}"

fail() { echo "[SMOKE] FAIL: $*" >&2; exit 1; }
ok()   { echo "[SMOKE] ok: $*"; }

# 1. wait for the API (deploydb runs before heimdall starts)
echo "[SMOKE] waiting up to ${STARTUP_TIMEOUT}s for ${API}/commands"
deadline=$((SECONDS + STARTUP_TIMEOUT))
until curl -fsS -o /dev/null "${API}/commands"; do
  (( SECONDS < deadline )) || fail "API did not come up in ${STARTUP_TIMEOUT}s"
  sleep 3
done
ok "API is up"

# 2. config was loaded and written to the database
# (filtered by id: the check is about these two entries, whatever else the config holds)
curl -fsS "${API}/commands?id=ping-0.0.1" | jq -e 'tostring | contains("ping-0.0.1")' > /dev/null \
  || fail "ping-0.0.1 command missing from /commands"
ok "ping command registered"

curl -fsS "${API}/clusters?id=localhost-0.0.1" | jq -e 'tostring | contains("localhost-0.0.1")' > /dev/null \
  || fail "localhost-0.0.1 cluster missing from /clusters"
ok "localhost cluster registered"

# 3. a write without a caller is rejected (current behavior: 401)
code="$(curl -s -o /dev/null -w '%{http_code}' -X POST "${API}/job" \
  -H 'Content-Type: application/json' -d '{}')"
[[ "${code}" == "401" ]] || fail "POST /job without user returned ${code}, expected 401"
ok "anonymous job submit rejected (401)"

# 4. submit an async ping job and wait for it to succeed
job_id="$(curl -fsS -X POST "${API}/job" -H "${USER_HEADER}" -H 'Content-Type: application/json' \
  -d '{"name":"ci-smoke","version":"0.0.1","command_criteria":["type:ping"],"cluster_criteria":["type:localhost"]}' \
  | jq -r '.id // empty')"
[[ -n "${job_id}" ]] || fail "job submit returned no id"
ok "job submitted: ${job_id}"

deadline=$((SECONDS + JOB_TIMEOUT))
status=""
while :; do
  status="$(curl -fsS "${API}/job/${job_id}/status" -H "${USER_HEADER}" | jq -r '.status // empty')"
  case "${status}" in
    SUCCEEDED) break ;;
    FAILED|KILLED|CANCELED) fail "job ended as ${status}" ;;
  esac
  (( SECONDS < deadline )) || fail "job still '${status}' after ${JOB_TIMEOUT}s"
  sleep 2
done
ok "job succeeded"

# 5. job output files are served
# stdout/stderr are copied to the archive in a background goroutine after the job finishes,
# so they can lag the SUCCEEDED status by a moment; retry briefly.
fetch_with_retry() {
  local url="$1" tries=10
  until curl -fsS -o /dev/null "${url}" -H "${USER_HEADER}"; do
    (( --tries > 0 )) || return 1
    sleep 1
  done
}
fetch_with_retry "${API}/job/${job_id}/stdout" || fail "stdout not served"
ok "stdout served"
fetch_with_retry "${API}/job/${job_id}/result" || fail "result not served to job owner"
ok "result served to job owner"

# 6. metrics are served on their own port, and count the job that just ran
METRICS_URL="${METRICS_URL:-http://localhost:9091/metrics}"
# read the whole scrape first: grep -q in a pipe exits at the first match, and under pipefail
# curl then fails writing the rest
metrics="$(curl -fsS "${METRICS_URL}")" || fail "no metrics at ${METRICS_URL}"
grep -qE '^heimdall_job_duration_microseconds_count\{[^}]*cluster="localhost-0.0.1"[^}]*command="ping-0.0.1"' <<< "${metrics}" \
  || fail "no ping job counted at ${METRICS_URL}"
ok "metrics served, ping job counted"

# 7. the api plugins in configs/local.yaml: a health check, and the metrics on the API port
[[ "$(curl -fsS "${BASE_URL}/health")" == '{"status":"ok"}' ]] || fail "GET /health did not answer {\"status\":\"ok\"}"
ok "health check answers ok"
metrics="$(curl -fsS "${BASE_URL}/metrics")" || fail "no metrics at ${BASE_URL}/metrics"
grep -qE '^heimdall_job_duration_microseconds_count\{[^}]*command="ping-0.0.1"' <<< "${metrics}" \
  || fail "metrics on the API port don't show the ping job"
ok "metrics served on the API port"

# 8. the web UI is reachable through its api entry at / (Next.js may start a little later)
deadline=$((SECONDS + 60))
until curl -fsS -o /dev/null "${BASE_URL}/jobs"; do
  (( SECONDS < deadline )) || fail "web UI not reachable at ${BASE_URL}/jobs"
  sleep 3
done
ok "web UI reachable"

echo "[SMOKE] all checks passed"
