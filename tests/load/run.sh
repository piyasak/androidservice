#!/usr/bin/env bash
# Self-contained control-plane benchmark with MOCK devices.
#
# Provisions a dedicated database (droidfleet_bench, recreated each run), a throwaway Ed25519
# entitlement key, a control plane on 127.0.0.1:${BENCH_PORT:-8090} and one mock worker, then runs
# tests/load/bench against it. Results: tests/load/results/<timestamp>.json and .md.
#
# Requires: a local PostgreSQL reachable as BENCH_ADMIN_URL with a role that may CREATE DATABASE,
# Go, curl, jq. Nothing is exposed beyond loopback. Mock devices run no Android OS: the numbers
# characterise control-plane/queue/worker-protocol overhead only.
set -euo pipefail
cd "$(dirname "$0")/../.."

PORT=${BENCH_PORT:-8090}
SIZES=${BENCH_SIZES:-1,5,10,25,50,100}
BOOT_MS=${MOCK_BOOT_MS:-300}
ADMIN_URL=${BENCH_ADMIN_URL:-postgres://droidfleet:droidfleet-dev@127.0.0.1:5432/postgres?sslmode=disable}
DB_URL=${ADMIN_URL/\/postgres\?/\/droidfleet_bench?}
STAMP=$(date -u +%Y%m%dT%H%M%SZ)
WORK=${BENCH_WORK_DIR:-$(mktemp -d "${TMPDIR:-/tmp}/droidfleet-bench.XXXXXX")}
RESULTS=tests/load/results
mkdir -p "$WORK" "$RESULTS"

for bin in go curl jq psql; do command -v "$bin" >/dev/null || { echo "missing $bin" >&2; exit 1; }; done

echo "work dir: $WORK"
go build -o "$WORK/controlplane" ./services/control-plane/cmd/controlplane
go build -o "$WORK/worker" ./services/worker/cmd/worker
go build -o "$WORK/licensectl" ./services/control-plane/cmd/licensectl
go build -o "$WORK/bench" ./tests/load/bench

psql "$ADMIN_URL" -v ON_ERROR_STOP=1 -qc "DROP DATABASE IF EXISTS droidfleet_bench" -c "CREATE DATABASE droidfleet_bench"

"$WORK/licensectl" keygen -id bench -out "$WORK" >"$WORK/keygen.txt"
PUBKEYS=$(grep '^ENTITLEMENT_PUBLIC_KEYS=' "$WORK/keygen.txt" | cut -d= -f2-)
DEMO_PASSWORD=$(openssl rand -hex 12)

pids=()
cleanup() { for p in "${pids[@]}"; do kill "$p" 2>/dev/null || true; done; wait 2>/dev/null || true; }
trap cleanup EXIT

env -i PATH="$PATH" HOME="$HOME" \
  DATABASE_URL="$DB_URL" LISTEN_ADDR="127.0.0.1:$PORT" PUBLIC_URL="http://127.0.0.1:$PORT" \
  JWT_SECRET="$(openssl rand -hex 32)" SECRETS_KEY="$(openssl rand -base64 32)" \
  NATS_URL=embedded NATS_DATA_DIR="$WORK/nats" ARTIFACT_DIR="$WORK/artifacts" \
  SEED_DEMO=true DEMO_PASSWORD="$DEMO_PASSWORD" DEV_ENROLL_TOKEN_FILE="$WORK/enroll.token" \
  ENTITLEMENT_PUBLIC_KEYS="$PUBKEYS" LOG_LEVEL=warn \
  "$WORK/controlplane" >"$WORK/controlplane.log" 2>&1 &
CP_PID=$!
pids+=("$CP_PID")

for _ in $(seq 1 100); do
  curl -fs "http://127.0.0.1:$PORT/readyz" >/dev/null 2>&1 && [ -s "$WORK/enroll.token" ] && break
  sleep 0.2
done
curl -fs "http://127.0.0.1:$PORT/readyz" >/dev/null || { echo "control plane not ready" >&2; tail -50 "$WORK/controlplane.log" >&2; exit 1; }

env -i PATH="$PATH" HOME="$HOME" \
  CONTROL_PLANE_URL="http://127.0.0.1:$PORT" ENROLL_TOKEN_FILE="$WORK/enroll.token" WORKER_NAME=bench-worker \
  DATA_DIR="$WORK/worker-data" ENGINES=mock WORKER_CONCURRENCY="${WORKER_CONCURRENCY:-64}" \
  MOCK_BOOT_MS="$BOOT_MS" MOCK_MAX_DEVICES=200 MOCK_CAPACITY_MB=262144 RESERVE_PCT=0 LOG_LEVEL=warn \
  "$WORK/worker" >"$WORK/worker.log" 2>&1 &
pids+=("$!")

api() { curl -fsS -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' "$@"; }
TOKEN=$(curl -fsS -H 'Content-Type: application/json' -d "{\"email\":\"owner@demo.local\",\"password\":\"$DEMO_PASSWORD\"}" \
  "http://127.0.0.1:$PORT/api/v1/auth/login" | jq -r .access_token)
TENANT=$(api "http://127.0.0.1:$PORT/api/v1/me" | jq -r '.memberships[0].id')
"$WORK/licensectl" sign -key "$WORK/bench.key" -id bench -tenant "$TENANT" -plan bench -devices 200 -runs 100 -workers 5 -days 1 >"$WORK/entitlement.json"
api -X POST -d @"$WORK/entitlement.json" "http://127.0.0.1:$PORT/api/v1/entitlements" >/dev/null
echo "entitlement: $(api "http://127.0.0.1:$PORT/api/v1/entitlements" | jq -c .effective)"

online=0
for _ in $(seq 1 50); do
  online=$(api "http://127.0.0.1:$PORT/api/v1/workers" | jq '[.items[] | select(.status=="online")] | length')
  [ "$online" -ge 1 ] && break
  sleep 0.2
done
[ "$online" -ge 1 ] || { echo "mock worker did not come online" >&2; cat "$WORK/worker.log" >&2; exit 1; }

DEMO_PASSWORD="$DEMO_PASSWORD" "$WORK/bench" -url "http://127.0.0.1:$PORT" -sizes "$SIZES" -cp-pid "$CP_PID" \
  -mock-boot-ms "$BOOT_MS" -out "$RESULTS/$STAMP.json" >/dev/null 2>"$WORK/bench.stderr" || { cat "$WORK/bench.stderr" >&2; exit 1; }

{
  echo "# Control-plane benchmark (MOCK devices) — $STAMP"
  echo
  echo "Command: \`make load\` (tests/load/run.sh), sizes $SIZES, MOCK_BOOT_MS=$BOOT_MS, one mock worker."
  echo "Host: $(nproc) CPUs, $(awk '/MemTotal/ {printf "%.1f GiB", $2/1048576}' /proc/meminfo) RAM, kernel $(uname -r)."
  echo
  echo "**Mock devices run no Android OS.** These numbers measure API, PostgreSQL, scheduler, queue and"
  echo "worker-protocol overhead plus the configured mock boot delay — not emulator performance."
  echo
  echo '```'
  sed -n '/^control-plane benchmark/,$p' "$WORK/bench.stderr"
  echo '```'
} >"$RESULTS/$STAMP.md"
cat "$RESULTS/$STAMP.md"
echo "results: $RESULTS/$STAMP.json"
