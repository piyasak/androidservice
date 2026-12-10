#!/usr/bin/env bash
# Measures idle memory of DroidFleet Desktop on Linux or macOS: launch with a fresh data directory, wait for
# the core, idle for IDLE_SECONDS, then sum memory per process kind (app, webview helpers, PostgreSQL).
# Linux reports RSS and PSS (PSS splits shared pages fairly); macOS reports RSS only (shared pages counted
# in every process, so totals overstate). Prints a Markdown table. Not a benchmark: one sample, one machine.
set -euo pipefail
bin=${1:?usage: desktop-idle-mem.sh <app-binary>}
idle=${IDLE_SECONDS:-30}
data=$(mktemp -d)
os=$(uname -s)
if [[ "$os" == "Linux" && -z "${DISPLAY:-}" ]]; then
  xvfb-run -a -s "-screen 0 1440x900x24" "$bin" -data-dir "$data" >/dev/null 2>&1 &
else
  "$bin" -data-dir "$data" >/dev/null 2>&1 &
fi
for _ in $(seq 1 480); do grep -q "desktop core ready" "$data/logs/desktop.log" 2>/dev/null && break; sleep 0.5; done
startup=$(grep -o '"startup_ms":[0-9]*' "$data/logs/desktop.log" | head -1 | cut -d: -f2 || true)
sleep "$idle"
me=$(id -u)
echo "| process kind | processes | RSS MiB | PSS MiB |"
echo "|---|---|---|---|"
if [[ "$os" == "Linux" ]]; then
  for p in $(pgrep -u "$me"); do
    c=$(cat "/proc/$p/comm" 2>/dev/null) || continue
    r=$(awk '/^Rss:/{print $2}' "/proc/$p/smaps_rollup" 2>/dev/null || echo 0)
    s=$(awk '/^Pss:/{print $2}' "/proc/$p/smaps_rollup" 2>/dev/null || echo 0)
    echo "$c ${r:-0} ${s:-0}"
  done
else
  # PostgreSQL children retitle themselves ("postgres: checkpointer"), so ps comm does not name them
  # "postgres"; pgrep matches the executable name, so classify those PIDs as postgres explicitly.
  pg=" $(pgrep -u "$me" postgres | tr '\n' ' ')"
  ps -U "$me" -o pid=,rss=,comm= | awk -v pg="$pg" '{pid=$1; rss=$2; $1=""; $2=""; sub(/^ +/,"");
      if (index(pg, " " pid " ")) {print "postgres", rss, "-"; next}
      n=split($0,a,"/"); name=a[n]; gsub(/ /,"_",name); print name, rss, "-"}'
fi | awk '{k=$1; if (k ~ /WebKit|WebContent|Networking|GPU/) k="webview"; else if (k=="postgres") k="postgres"; else if (k ~ /^(droidfleet|DroidFleet)/) k="app"; else next;
          r[k]+=$2; if ($3!="-") s[k]+=$3; n[k]++}
     END {for (k in r) {ps = (k in s) ? sprintf("%.1f", s[k]/1024) : "n/a"; printf "| %s | %d | %.1f | %s |\n", k, n[k], r[k]/1024, ps; tr+=r[k]; ts+=s[k]}
          printf "| **total** | | %.1f | %s |\n", tr/1024, (ts>0 ? sprintf("%.1f", ts/1024) : "n/a")}'
echo ""
echo "core startup (fresh data dir, includes PostgreSQL download and initdb): ${startup:-unknown} ms; idle ${idle} s"
pkill -u "$me" -f "^${bin}( |$)" || true # anchor on argv[0] so this script itself is not matched
for _ in $(seq 1 40); do pgrep -u "$me" postgres >/dev/null || break; sleep 0.5; done
echo "postgres processes left after quit: $(pgrep -u "$me" postgres | wc -l | tr -d ' ')"
