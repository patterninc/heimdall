#!/usr/bin/env bash
# Coverage helpers for a Go cover profile.
#
#   coverage.sh summary  <profile> <exclude-regex>             markdown table per package + total
#   coverage.sh check    <profile> <exclude-regex> <baseline>  fail if total < baseline
#   coverage.sh baseline <profile> <exclude-regex> <baseline>  write current total to baseline
#
# Statement coverage is computed straight from the profile (block = file:pos numStmts count),
# so packages with tests are weighted by size. Code matching <exclude-regex> (generated code,
# test-only helpers) is left out so the numbers measure prod code.
set -euo pipefail

mode="${1:?mode}"
profile="${2:?profile}"
exclude="${3:-}"
baseline_file="${4:-}"
# allowed drop, in percentage points, to absorb rounding noise
tolerance="${COVER_TOLERANCE:-0.1}"

if [[ ! -s "${profile}" ]]; then
  echo "[COVER] profile ${profile} not found or empty; run 'make go-cover' first" >&2
  exit 1
fi

module="$(go list -m)"

# per-package "pkg covered total" lines, then a final "TOTAL covered total" line
stats() {
  tail -n +2 "${profile}" |
    { if [[ -n "${exclude}" ]]; then grep -Ev -- "${exclude}" || true; else cat; fi; } |
    awk -v mod="${module}/" '
      {
        split($1, a, ":"); file = a[1]
        pkg = file; sub(/\/[^\/]+$/, "", pkg); sub("^" mod, "", pkg)
        # a block can appear more than once (one line per test binary); keep the max count
        key = $1
        stmts[key] = $2; pkgof[key] = pkg
        if (($3 + 0) > (hit[key] + 0)) hit[key] = $3
      }
      END {
        for (k in stmts) {
          p = pkgof[k]; tot[p] += stmts[k]; T += stmts[k]
          if (hit[k] > 0) { cov[p] += stmts[k]; C += stmts[k] }
        }
        for (p in tot) printf "%s %d %d\n", p, cov[p], tot[p]
        printf "TOTAL %d %d\n", C, T
      }'
}

pct() { awk -v c="$1" -v t="$2" 'BEGIN { if (t == 0) print "0.0"; else printf "%.1f", 100 * c / t }'; }

total_pct() {
  read -r _ c t < <(stats | grep '^TOTAL ')
  pct "${c}" "${t}"
}

case "${mode}" in
  summary)
    echo "| Package | Covered | Statements | Coverage |"
    echo "|---|---:|---:|---:|"
    stats | grep -v '^TOTAL ' | sort | while read -r p c t; do
      echo "| \`${p}\` | ${c} | ${t} | $(pct "${c}" "${t}")% |"
    done
    read -r _ c t < <(stats | grep '^TOTAL ')
    echo "| **Total** (prod code; generated and test-only code excluded) | ${c} | ${t} | **$(pct "${c}" "${t}")%** |"
    ;;

  check)
    [[ -n "${baseline_file}" ]] || { echo "baseline file required" >&2; exit 2; }
    current="$(total_pct)"
    if [[ ! -f "${baseline_file}" ]]; then
      echo "[COVER] no baseline at ${baseline_file}; current total ${current}% (run 'make go-cover-baseline')"
      exit 0
    fi
    baseline="$(tr -d '[:space:]' < "${baseline_file}")"
    echo "[COVER] total ${current}% vs baseline ${baseline}% (tolerance ${tolerance})"
    if awk -v c="${current}" -v b="${baseline}" -v t="${tolerance}" 'BEGIN { exit !(c + t < b) }'; then
      echo "[COVER] coverage dropped below the baseline" >&2
      exit 1
    fi
    if awk -v c="${current}" -v b="${baseline}" 'BEGIN { exit !(c > b + 0.5) }'; then
      echo "[COVER] coverage is up; consider 'make go-cover-baseline' and committing ${baseline_file}"
    fi
    ;;

  baseline)
    [[ -n "${baseline_file}" ]] || { echo "baseline file required" >&2; exit 2; }
    current="$(total_pct)"
    mkdir -p "$(dirname "${baseline_file}")"
    echo "${current}" > "${baseline_file}"
    echo "[COVER] baseline set to ${current}% in ${baseline_file}"
    ;;

  *)
    echo "unknown mode: ${mode} (summary|check|baseline)" >&2
    exit 2
    ;;
esac
