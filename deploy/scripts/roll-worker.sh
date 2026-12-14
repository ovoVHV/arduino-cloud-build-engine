#!/usr/bin/env bash
# One Linux systemd host, two ESP32 SDKs, three pools. Run as root.
# Usage: bash deploy/scripts/roll-worker.sh /absolute/path/to/verified-worker
# The versioned drop-in is installed only for this host layout.
# Optional $2: qualified /opt/acbe-board-layers/RELEASE directory.
set -Eeuo pipefail
umask 077
[[ $EUID == 0 && ( $# == 1 || $# == 2 ) && $1 == /* && -x $1 && -f $1 ]]
exec 9>/run/acbe-worker-roll.lock
flock -n 9
bin=/usr/local/bin/acbe-worker-agent
envfile=/etc/acbe/env
cfg=/etc/systemd/system/acbe-worker.service.d/60-local-operations.conf
index=/var/cache/acbe-worker-audit
board_cfg=/etc/systemd/system/acbe-worker.service.d/70-board-layer.conf
[[ -f $bin && ! -L $bin && -f $envfile && ! -L $index && ! -L $cfg ]]
[[ $(systemctl show -p MainPID --value acbe-worker) != 0 ]]
systemctl is-active --quiet acbe-worker
curl -fsS --max-time 4 http://127.0.0.1:8088/readyz >/dev/null
if grep -Eq '^(ACBE_OPS_ADDR|ACBE_RUNTIME_GC|ACBE_RUNTIME_BUDGET_MB|ACBE_AUDIT_CACHE_DIR|ACBE_WARM_PRESETS|ACBE_PRESET_DIR|ACBE_ADAPTIVE_SLOTS|ACBE_INCREMENTAL)=' "$envfile"; then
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
Environment=ACBE_WARM_PRESETS=true
Environment=ACBE_PRESET_DIR=/var/cache/acbe-worker-presets
Environment=ACBE_ADAPTIVE_SLOTS=true
Environment=ACBE_INCREMENTAL=true
KillMode=mixed
TimeoutStopSec=110s
UNIT
board_opts=()
layer=""
if [[ -f $board_cfg ]]; then
  cp -p "$board_cfg" "$backup/previous-board.conf"
  layer=$(sed -n 's|^EnvironmentFile=\(/opt/acbe-board-layers/[^/]*\)/qualified.env$|\1|p' "$board_cfg")
  test -n "$layer"
fi
if [[ $# == 2 ]]; then
  layer=$2
  test -n "$layer"
fi
if [[ -n $layer ]]; then
  bash "$(dirname "$0")/board-layer.sh" "$layer" >"$backup/next-board.conf"
  while IFS= read -r setting; do
    case "$setting" in
      BindReadOnlyPaths=*|EnvironmentFile=*) board_opts+=(-p "$setting");;
    esac
  done < "$backup/next-board.conf"
  [[ $# == 2 ]] || cmp "$board_cfg" "$backup/next-board.conf"
fi
unit=acbe-handoff-$$
idle() {
  [[ $(cd /tmp && runuser -u postgres -- psql -XAtq -d acbe -c "select count(*) from build_jobs where status in ('running','queued')") == 0 ]]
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
    if [[ -e $backup/previous-board.conf ]]; then
      cp -p "$backup/previous-board.conf" "$board_cfg" || exit 2
    elif [[ -e $backup/next-board.conf ]]; then
      rm -f -- "$board_cfg"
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
# Prepare through the same audited board mounts while the previous worker
# still serves traffic. This command never consumes messages or creates jobs.
idle
presets=/var/cache/acbe-worker-presets
test ! -L "$presets"
install -d -m700 "$presets"
systemd-run --wait --pipe --collect --quiet -p "EnvironmentFile=$envfile" "${board_opts[@]}" \
  -p Nice=12 -p CPUWeight=20 -p "Environment=ACBE_AUDIT_CACHE_DIR=$index" \
  "$backup/next" -prepare-presets -preset-dir "$presets" -runtime-gc report -require-precompiled -tmp /dev/shm/acbe-audit-roll
idle
systemd-run --quiet --collect --unit="$unit" -p "EnvironmentFile=$envfile" "${board_opts[@]}" \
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
if [[ -e $backup/next-board.conf ]]; then
  install -m644 "$backup/next-board.conf" "$board_cfg"
fi
replace "$backup/next"
systemctl daemon-reload
systemctl start acbe-worker
ready 9091
curl -fsS --max-time 5 http://127.0.0.1:9092/ >/dev/null
curl -fsS --max-time 4 http://127.0.0.1:8088/readyz >/dev/null
cmp "$backup/next" "$bin"
echo "Worker activated, draining bridge $unit"
