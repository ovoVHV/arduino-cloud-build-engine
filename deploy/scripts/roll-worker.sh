#!/usr/bin/env bash
# One Linux systemd host, two ESP32 SDKs, three pools. Run as root.
# Usage: bash deploy/scripts/roll-worker.sh /absolute/path/to/verified-worker
# The versioned drop-in is installed only for this host layout.
set -Eeuo pipefail
umask 077
[[ $EUID == 0 && $# == 1 && $1 == /* && -x $1 && -f $1 ]]
exec 9>/run/acbe-worker-roll.lock
flock -n 9
bin=/usr/local/bin/acbe-worker-agent
envfile=/etc/acbe/env
cfg=/etc/systemd/system/acbe-worker.service.d/60-local-operations.conf
index=/var/cache/acbe-worker-audit
[[ -f $bin && ! -L $bin && -f $envfile && ! -L $index && ! -L $cfg ]]
[[ $(systemctl show -p MainPID --value acbe-worker) != 0 ]]
systemctl is-active --quiet acbe-worker
curl -fsS --max-time 4 http://127.0.0.1:8088/readyz >/dev/null
if grep -Eq '^(ACBE_OPS_ADDR|ACBE_RUNTIME_GC|ACBE_RUNTIME_BUDGET_MB|ACBE_AUDIT_CACHE_DIR)=' "$envfile"; then
  echo 'Resolve competing EnvironmentFile settings before rollout.' >&2
  exit 1
fi
if [[ -e $cfg ]]; then
  grep -qx '# acbe-managed-local-operations' "$cfg"
else
  [[ -z $(ss -H -ltn 'sport = :9092') ]]
fi
[[ -z $(ss -H -ltn 'sport = :19093') ]]
install -d -m700 "$index"
backup=$(mktemp -d /root/acbe-worker-release-XXXXXXXX)
echo "Backup $backup"
install -m755 "$bin" "$backup/previous"
install -m755 "$1" "$backup/next"
if [[ -e $cfg ]]; then cp -p "$cfg" "$backup/previous.conf"; fi
cat > "$backup/next.conf" <<'UNIT'
# acbe-managed-local-operations
[Service]
Environment=ACBE_OPS_ADDR=127.0.0.1:9092
Environment=ACBE_AUDIT_CACHE_DIR=/var/cache/acbe-worker-audit
Environment=ACBE_RUNTIME_GC=apply
Environment=ACBE_RUNTIME_BUDGET_MB=6144
KillMode=mixed
TimeoutStopSec=110s
UNIT
unit=acbe-handoff-$$
# Warm and check all target digests before allowing the bridge to fetch jobs.
systemd-run --wait --pipe --collect --quiet -p "EnvironmentFile=$envfile" \
  -p "Environment=ACBE_AUDIT_CACHE_DIR=$index" \
  "$backup/next" -audit-only -require-precompiled -tmp /dev/shm/acbe-audit-roll
idle() {
  [[ $(runuser -u postgres -- psql -XAtq -d acbe -c "select count(*) from build_jobs where status in ('running','queued')") == 0 ]]
}
ready() {
  local response
  for i in $(seq 1 110); do
    if response=$(curl --max-time 3 -fs "http://127.0.0.1:$1/readyz") && [[ $response == '{"ready_pools":3,"total_pools":3}' ]]; then
       echo "Worker $1 ready"
       return 0
    fi
    sleep 1
  done
  return 1
}
replace() {
  install -m755 "$1" "$bin.next-$$"
  mv -fT "$bin.next-$$" "$bin"
}
bridge=0
changed=0
finish() {
  local rc=$?
  trap - EXIT
  set +e
  if (( rc != 0 && changed )); then
    echo "Restoring $backup/previous" >&2
    systemctl stop acbe-worker
    replace "$backup/previous" || exit 2
    if [[ -f $backup/previous.conf ]]; then
      cp -p "$backup/previous.conf" "$cfg" || exit 2
    else
      rm -f -- "$cfg"
    fi
    systemctl daemon-reload && systemctl start acbe-worker || exit 2
    for i in $(seq 1 120); do
      if curl --max-time 2 -fs http://127.0.0.1:9091/healthz >/dev/null; then break; fi
      sleep 1
    done
    curl --max-time 3 -fs http://127.0.0.1:9091/healthz >/dev/null || exit 2
  fi
  if (( bridge )); then systemctl stop "$unit" || exit 2; fi
  exit "$rc"
}
trap finish EXIT
trap 'exit 1' INT TERM
idle
systemd-run --quiet --collect --unit="$unit" -p "EnvironmentFile=$envfile" \
  -p "Environment=ACBE_AUDIT_CACHE_DIR=$index" -p KillMode=mixed -p TimeoutStopSec=110s \
  "$backup/next" -bwrap -cgroup -fastpath -require-tmpfs -require-precompiled -lease 60s \
  -worker-id "$unit" -max-compiles 1 -slots 1 -metrics-addr 127.0.0.1:19093 -ops-addr= -runtime-gc=report
bridge=1
ready 19093
idle
systemctl is-active --quiet "$unit"
changed=1
systemctl stop acbe-worker
mkdir -p "$(dirname "$cfg")"
install -m644 "$backup/next.conf" "$cfg"
replace "$backup/next"
systemctl daemon-reload
systemctl start acbe-worker
ready 9091
curl -fsS --max-time 5 http://127.0.0.1:9092/ >/dev/null
curl -fsS --max-time 4 http://127.0.0.1:8088/readyz >/dev/null
cmp "$backup/next" "$bin"
echo "Worker activated, draining bridge $unit"
