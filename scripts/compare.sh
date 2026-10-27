#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
mkdir -p reports
# Same data and offered load. No interaction writes during the comparison.
export EVENT_PERCENT=0
restore(){ BASELINE=false docker compose up -d --no-deps api; }
trap restore EXIT
for mode in baseline optimized; do
  if [ "$mode" = baseline ]; then export BASELINE=true; else export BASELINE=false; fi
  docker compose up -d --no-deps api
  python3 -c 'import sys;sys.path.insert(0,"scripts");from demo import wait_ready;wait_ready("http://127.0.0.1:8080")'
  LABEL="$mode-warmup" DURATION=10s docker compose run --rm load
  LABEL="$mode" docker compose run --rm load
done
echo 'Saved reports/baseline.json and reports/optimized.json. Compare p99, errors, fallbacks, cache hits, and dropped iterations together.'
