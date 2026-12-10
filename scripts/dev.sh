#!/usr/bin/env bash
# Runs the control plane and one worker locally using .env. Ctrl-C stops both.
set -euo pipefail
cd "$(dirname "$0")/.."
[[ -f .env ]] || { echo "no .env; run 'make env' first" >&2; exit 1; }
set -a; source .env; set +a
mkdir -p .dev data
wk=""
./bin/droidfleet-controlplane & cp=$!
trap 'kill $cp $wk 2>/dev/null || true; wait' EXIT INT TERM
for _ in $(seq 1 60); do
  curl -fsS "${PUBLIC_URL}/readyz" >/dev/null 2>&1 && break
  sleep 0.5
done
./bin/droidfleet-worker & wk=$!
echo "DroidFleet running at ${PUBLIC_URL} (control plane pid $cp, worker pid $wk)"
wait
