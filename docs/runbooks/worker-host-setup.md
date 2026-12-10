# Runbook: worker host setup

> Every command in this runbook changes the kernel, modules, firewall or virtualization settings of
> a host. **Run them only with the host administrator's approval, on hosts dedicated to DroidFleet.**
> DroidFleet never runs them itself. The worker only *probes* and reports what it finds.

## 1. Probe first
```bash
./scripts/host-probe.sh
```
The probe reports OS and arch, CPU, memory, free disk, `/dev/kvm`, binder, and the presence of
docker, adb, emulator and launch_cvd. When a worker enrolls, it reports the same facts as
capabilities with reasons. The scheduler never places a device on an engine the host cannot run.

Example output from the development host where this release was built (no KVM, no binder, so
mock only):
```
kvm=absent (Cuttlefish/AVD x86 acceleration unavailable)
binder=absent (Redroid unavailable)
```

## 2. Pick an engine

| Host | Engine | Needs |
|---|---|---|
| Linux x86-64 / ARM64 | `redroid` | binder (binderfs) in the kernel, Docker, a license-reviewed Redroid image |
| Linux x86-64 with KVM | `cuttlefish` | **probe-only in this release** |
| macOS Apple Silicon | `avd` | **probe-only in this release** |
| Physical devices | `adb` | adb, USB, serials listed in `ADB_ALLOWED_SERIALS` |

**Isolation warning:** Redroid containers share the host kernel and run `--privileged`. They are not a
boundary between mutually hostile tenants. Dedicate Redroid hosts to a single tenant, or use VM-based
isolation per tenant.

## 3. Redroid prerequisites (administrator)
```bash
# Kernel modules (Ubuntu 22.04+/24.04 generic kernels ship binder_linux; others may need a custom kernel)
sudo modprobe binder_linux devices="binder,hwbinder,vndbinder"
echo 'binder_linux' | sudo tee /etc/modules-load.d/redroid.conf
echo 'options binder_linux devices=binder,hwbinder,vndbinder' | sudo tee /etc/modprobe.d/redroid.conf
# Docker Engine (distribution docs); add the worker's service user to the docker group
sudo usermod -aG docker droidfleet
# adb for device control
sudo apt-get install -y adb
```
Then re-run `./scripts/host-probe.sh`. It should report `binder=present`.

Images: register the image reference under **Catalog → Images**, review its license, then approve
it. Do not use images that bundle Google Play/GMS unless you hold redistribution rights.

## 4. KVM (for future Cuttlefish/AVD support; administrator)
```bash
egrep -c '(vmx|svm)' /proc/cpuinfo          # >0 means CPU virtualization is available (enable VT-x/AMD-V in firmware if 0)
sudo apt-get install -y qemu-kvm
sudo usermod -aG kvm droidfleet
```

## 5. Network
- ADB ports are published on **127.0.0.1 only** by the adapter. Never open them in the firewall.
- The worker makes outbound HTTPS requests to the control plane only; it needs no inbound ports.
- Example host firewall (administrator):
  ```bash
  sudo ufw default deny incoming
  sudo ufw allow from <admin-net> to any port 22 proto tcp
  sudo ufw enable
  ```

## 6. Run the worker
```bash
sudo useradd --system --home /var/lib/droidfleet droidfleet
sudo install -o droidfleet -m 0750 -d /var/lib/droidfleet
# /etc/droidfleet/worker.env (mode 0600):
#   CONTROL_PLANE_URL=https://fleet.example.com
#   ENROLL_TOKEN=<single-use token>      # remove after first start
#   WORKER_NAME=host-01
#   ENGINES=redroid
#   DATA_DIR=/var/lib/droidfleet
#   CREDENTIAL_FILE=/var/lib/droidfleet/credential.json
#   RESERVE_PCT=20                       # PRD: reserve 20% RAM until measured
#   WORKER_CONCURRENCY=8
```
Run it under systemd with `User=droidfleet`, `EnvironmentFile=/etc/droidfleet/worker.env` and
`Restart=on-failure`.

## 7. Validate on real hardware (not yet done for this release)
1. Create one device on the new worker. Record the time to `running`, then open **Live** and
   check that the screen and input work.
2. Install the synthetic app and run the demo workflow.
3. Run `make load` adapted to the real engine (`BENCH_SIZES=1,5,10`), and record CPU, RAM, disk
   and failures in `PROGRESS.md`. Do not extrapolate capacity from mock results.
