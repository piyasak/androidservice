#!/usr/bin/env bash
# End-to-end API smoke test against a running stack with a mock worker:
# login -> create device -> install synthetic app -> run the seeded demo workflow -> verify.
# Usage: BASE_URL=http://127.0.0.1:8080 DEMO_PASSWORD=... ./scripts/smoke.sh
set -euo pipefail
BASE_URL=${BASE_URL:-http://127.0.0.1:8080}
: "${DEMO_PASSWORD:?set DEMO_PASSWORD}"
command -v jq >/dev/null || { echo "jq is required" >&2; exit 2; }
API="$BASE_URL/api/v1"
step() { printf '==> %s\n' "$*"; }
fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }

login() {
  jq -n --arg e "$1" --arg p "$DEMO_PASSWORD" '{email:$e,password:$p}' |
    curl -fsS -H 'Content-Type: application/json' --data-binary @- "$API/auth/login" | jq -r .access_token
}
call() { # method path [json]
  local m=$1 p=$2 body=${3:-}
  if [[ -n $body ]]; then
    curl -sS -X "$m" -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' -H "Idempotency-Key: smoke-$RANDOM-$RANDOM" --data-binary "$body" "$API$p"
  else
    curl -sS -X "$m" -H "Authorization: Bearer $TOKEN" "$API$p"
  fi
}
wait_for() { # description, command producing "true"
  local what=$1; shift
  for _ in $(seq 1 120); do
    [[ $("$@") == "true" ]] && return 0
    sleep 0.5
  done
  fail "timed out waiting for $what"
}

step "health"
curl -fsS "$BASE_URL/readyz" | jq -c .

step "login as admin@demo.local"
TOKEN=$(login admin@demo.local)
[[ -n $TOKEN && $TOKEN != null ]] || fail "login"

step "worker online"
wait_for "online worker" bash -c "curl -sS -H 'Authorization: Bearer $TOKEN' $API/workers | jq '[.items[]|select(.status==\"online\")]|length>0'"

PROFILE=$(call GET /profiles | jq -r '.items[]|select(.name=="phone-small").id')
IMAGE=$(call GET /images | jq -r '.items[]|select(.name=="mock-android-14-x86_64").id')
NAME="smoke-$(date +%s)"
step "create + start device $NAME"
DEV=$(call POST /devices "$(jq -n --arg n "$NAME" --arg p "$PROFILE" --arg i "$IMAGE" '{name:$n,profile_id:$p,image_id:$i,start:true,labels:{suite:"smoke"}}')" | jq -r .device.id)
[[ $DEV =~ ^[0-9a-f-]{36}$ ]] || fail "create device: $DEV"
wait_for "device running" bash -c "curl -sS -H 'Authorization: Bearer $TOKEN' $API/devices/$DEV | jq '.state==\"running\"'"
call GET "/devices/$DEV" | jq -c '{name,state,engine,is_mock,worker_name}'

step "install synthetic app"
APP=$(call GET /apps | jq -r '.items[]|select(.package_name=="com.droidfleet.synthetic").id')
call POST "/devices/$DEV/apps" "$(jq -n --arg a "$APP" '{app_id:$a}')" | jq -c .
wait_for "app installed" bash -c "curl -sS -H 'Authorization: Bearer $TOKEN' $API/devices/$DEV/apps | jq '[.items[]|select(.status==\"installed\")]|length>0'"

step "run seeded workflow"
WF=$(call GET /workflows | jq -r '.items[]|select(.name=="Synthetic login and add items").id')
RUN=$(call POST /runs "$(jq -n --arg w "$WF" --arg d "$DEV" '{workflow_id:$w,target:{device_ids:[$d]},inputs:{username:"smoke"}}')" | jq -r .run_id)
[[ $RUN =~ ^[0-9a-f-]{36}$ ]] || fail "create run: $RUN"
wait_for "run finished" bash -c "curl -sS -H 'Authorization: Bearer $TOKEN' $API/runs/$RUN | jq '.status==\"succeeded\" or .status==\"failed\"'"
RESULT=$(call GET "/runs/$RUN")
echo "$RESULT" | jq -c '{status, steps: (.devices[0].steps|length), failed: [.devices[0].steps[]|select(.status=="failed")|.node_id]}'
[[ $(echo "$RESULT" | jq -r .status) == succeeded ]] || fail "run did not succeed"
ART=$(echo "$RESULT" | jq -r '[.devices[0].steps[]|select(.artifact_id!=null)][0].artifact_id')
URL=$(call POST "/artifacts/$ART/url" '{}' | jq -r .url)
CT=$(curl -sS -o /dev/null -w '%{content_type} %{http_code} %{size_download}' "$BASE_URL$URL")
echo "screenshot: $CT"
[[ $CT == image/jpeg\ 200* ]] || fail "screenshot artifact"

step "viewer cannot stop the device"
TOKEN=$(login viewer@demo.local)
CODE=$(curl -sS -o /dev/null -w '%{http_code}' -X POST -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' --data '{"action":"stop"}' "$API/devices/$DEV/actions")
[[ $CODE == 403 ]] || fail "viewer stop returned $CODE"

step "cleanup"
TOKEN=$(login admin@demo.local)
call POST "/devices/$DEV/actions" '{"action":"stop"}' >/dev/null
wait_for "device stopped" bash -c "curl -sS -H 'Authorization: Bearer $TOKEN' $API/devices/$DEV | jq '.state==\"stopped\"'"
CODE=$(curl -sS -o /dev/null -w '%{http_code}' -X DELETE -H "Authorization: Bearer $TOKEN" "$API/devices/$DEV?confirm=$NAME")
[[ $CODE == 202 || $CODE == 200 ]] || fail "delete returned $CODE"
echo "SMOKE OK"
