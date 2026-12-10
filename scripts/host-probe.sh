#!/usr/bin/env bash
# Read-only host probe for DroidFleet worker prerequisites. Changes nothing on the host.
set -u
echo "os=$(uname -s) arch=$(uname -m) kernel=$(uname -r)"
echo "cpus=$(nproc 2>/dev/null || sysctl -n hw.ncpu)"
if [ -r /proc/meminfo ]; then awk '/MemTotal|MemAvailable/ {printf "%s=%d MiB\n",$1,$2/1024}' /proc/meminfo; fi
df -h . | tail -1 | awk '{print "disk_free="$4}'
[ -e /dev/kvm ] && echo "kvm=present" || echo "kvm=absent (Cuttlefish/AVD x86 acceleration unavailable)"
if grep -qs binder /proc/filesystems || [ -e /dev/binder ] || [ -d /dev/binderfs ]; then echo "binder=present"; else echo "binder=absent (Redroid unavailable)"; fi
for b in docker adb emulator avdmanager launch_cvd; do command -v "$b" >/dev/null && echo "bin.$b=$(command -v $b)" || echo "bin.$b=missing"; done
docker info >/dev/null 2>&1 && echo "docker_daemon=reachable" || echo "docker_daemon=unreachable"
echo "NOTE: enabling KVM/binder requires administrator action; see docs/runbooks/worker-host-setup.md"
