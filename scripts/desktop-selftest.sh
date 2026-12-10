#!/usr/bin/env bash
# Runs the DroidFleet Desktop UI self-test against a built app binary with a fresh data directory.
# On Linux without a display it uses xvfb-run. Prints the JSON report and exits non-zero on failure.
set -euo pipefail
bin=${1:?usage: desktop-selftest.sh <path-to-app-binary> [report.json]}
report=${2:-$(mktemp -d)/selftest.json}
data=$(mktemp -d)
cmd=("$bin" -data-dir "$data" -selftest "$report")
if [[ "$(uname -s)" == "Linux" && -z "${DISPLAY:-}" ]]; then
  cmd=(xvfb-run -a -s "-screen 0 1440x900x24" "${cmd[@]}")
fi
start=$(date +%s)
set +e
if command -v timeout >/dev/null; then
  timeout 600 "${cmd[@]}"
else # macOS has no GNU timeout
  perl -e 'alarm shift; exec @ARGV' 600 "${cmd[@]}"
fi
code=$?
set -e
echo "exit=$code wall_s=$(( $(date +%s) - start ))"
if [[ -f "$report" ]]; then cat "$report"; else echo "no report written"; fi
if [[ $code -ne 0 ]]; then
  echo "--- desktop.log ---"; tail -n 50 "$data/logs/desktop.log" 2>/dev/null || true
  echo "--- postgres.log ---"; tail -n 30 "$data/logs/postgres.log" 2>/dev/null || true
fi
exit $code
