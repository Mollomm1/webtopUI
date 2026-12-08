#!/usr/bin/env bash
# Phase 1 exit criterion: N concurrent sessions on one host.
#
#   WEBTOPUI_E2E_PASSWORD=... scripts/load-test.sh [sessions] [hold-seconds]
#
# Runs e2e/tests/load.spec.ts (launch N sessions at once, open every stream,
# hold, re-check, delete) and samples `docker stats` for webtopUI session
# containers every 10 s into load-stats.csv. Needs Docker access and the e2e
# dependencies (cd e2e && npm ci && npx playwright install --with-deps chromium).
set -euo pipefail
N=${1:-10}
HOLD=${2:-120}
cd "$(dirname "$0")/.."
OUT=${WEBTOPUI_LOAD_OUT:-$PWD/load-stats.csv}
DOCKER=${DOCKER:-docker}

echo "time,container,cpu_percent,mem_usage,mem_percent,pids" > "$OUT"
sample() {
  while :; do
    ids=$($DOCKER ps -q --filter label=webtopui.managed=true --filter label=webtopui.kind=session)
    if [ -n "$ids" ]; then
      # shellcheck disable=SC2086
      $DOCKER stats --no-stream --format '{{.Name}},{{.CPUPerc}},{{.MemUsage}},{{.MemPerc}},{{.PIDs}}' $ids 2>/dev/null |
        sed "s/^/$(date +%T),/" >> "$OUT" || true
    fi
    sleep 10
  done
}
sample &
SAMPLER=$!
trap 'kill $SAMPLER 2>/dev/null || true' EXIT

echo "host: $(nproc) CPUs, $(free -m | awk '/Mem:/ {printf "%.1f", $2/1024}') GiB RAM, Docker $($DOCKER version -f '{{.Server.Version}}')"
(cd e2e && WEBTOPUI_E2E_LOAD="$N" WEBTOPUI_E2E_LOAD_HOLD="$HOLD" npx playwright test load --reporter=list)

kill $SAMPLER 2>/dev/null || true
echo
echo "per-session peaks (samples in $OUT):"
awk -F, 'NR > 1 {
  cpu = $3; sub(/%/, "", cpu); mem = $4; sub(/ \/.*/, "", mem)
  v = mem + 0; if (mem ~ /GiB/) v *= 1024; else if (mem ~ /KiB/) v /= 1024
  if (cpu + 0 > maxcpu[$2]) maxcpu[$2] = cpu + 0
  if (v > maxmem[$2]) maxmem[$2] = v
  t[$1] += v
} END {
  n = 0; for (c in maxmem) { n++; tc += maxcpu[c]; tm += maxmem[c] }
  for (s in t) if (t[s] > peak) peak = t[s]
  if (n) printf "  %d sessions: avg peak %.0f%% CPU, avg peak %.0f MiB RAM; all sessions together peaked at %.1f GiB\n", n, tc / n, tm / n, peak / 1024
}' "$OUT"
