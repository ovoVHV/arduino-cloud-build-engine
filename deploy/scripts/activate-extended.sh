#!/usr/bin/env bash
# First deployment only. Run from a clean verified checkout on the single-node host.
set -euo pipefail
cd "$(dirname "$0")/../.."
[[ $EUID == 0 && ${1:-} == --activate ]] || { echo "Requires root and --activate"; exit 1; }
[[ -z $(git status --porcelain) ]] || { echo "Checkout is not clean"; exit 1; }
exec 9>/run/lock/acbe-extended-release.lock
flock -n 9
version=$(git rev-parse HEAD)
dir=/opt/acbe-releases/"${version:0:12}"
sdk=/opt/acbe-boards-20270101
go=${GO_BIN:-go}
worker=/usr/local/bin/acbe-worker-extended
api=/usr/local/bin/acbe-api-server
unit=/etc/systemd/system/acbe-worker-extended.service
feature=/etc/systemd/system/acbe-api.service.d/93-extended-boards.conf
[[ -x $api && ! -e $worker && ! -e $unit && ! -e $feature ]] || { echo "Not a first deployment"; exit 1; }
idle() {
  local count
  count=$(runuser -u postgres -- psql -X -qAt -v ON_ERROR_STOP=1 -d acbe -c \
    "SELECT count(*) FROM build_jobs WHERE status IN ('running','queued') OR created_at > now() - interval '5 minutes'")
  [[ $count == 0 ]] || { echo "Recent or in-flight builds. Release paused."; return 1; }
}
ready() {
  for _ in {1..60}; do
    if curl -fs --max-time 3 "http://127.0.0.1:$1/readyz" >/dev/null; then return 0; fi
    sleep 1
  done
  return 1
}
idle
mkdir -p "$dir"/{new,backup}
export GOMAXPROCS=2
nice -n 14 bash deploy/scripts/prepare-extended.sh
nice -n 14 "$go" build -trimpath -o "$dir/new/acbe-worker-extended" ./cmd/worker-agent
nice -n 14 "$go" build -trimpath -o "$dir/new/acbe-api-server" ./cmd/api-server
ACBE_TEST_EXTENDED_LIBS=1 ACBE_TEST_EXTENDED_BASE="$sdk" nice -n 14 "$go" test -run '^TestExtendedMatrix$' -v -timeout 25m -count=1 ./internal/compiler
read -ra args <<<"$(sed -n 's|^ExecStart=/usr/local/bin/acbe-worker-extended ||p' deploy/systemd/acbe-worker-extended.service)"
[[ ${#args[@]} -gt 5 ]]
systemd-run --quiet --collect --wait --pipe -p EnvironmentFile=/etc/acbe/env "$dir/new/acbe-worker-extended" "${args[@]}" -audit-only
idle
cp -a "$api" "$dir/backup/acbe-api-server"
api_changed=false
rollback() {
  trap - ERR INT TERM
  set +e
  if [[ -f $feature ]]; then mv "$feature" "$dir/backup/"; fi
  if $api_changed; then
    install -m755 "$dir/backup/acbe-api-server" "$api.rollback" && mv -f "$api.rollback" "$api"
  fi
  systemctl daemon-reload
  if $api_changed; then
    systemctl restart acbe-api && ready 8088 || { echo "Check API recovery immediately"; exit 1; }
  fi
  # Do not stop a worker that may already be handling an admitted job.
  if ! $api_changed || idle; then
    systemctl disable --now acbe-worker-extended
    if [[ -f $worker ]]; then mv "$worker" "$dir/backup/"; fi
    if [[ -f $unit ]]; then mv "$unit" "$dir/backup/"; fi
    systemctl daemon-reload
  fi
  echo "Activation interrupted. Check services and $dir/backup."
  exit 1
}
trap rollback ERR INT TERM
install -m755 "$dir/new/acbe-worker-extended" "$worker"
install -m644 deploy/systemd/acbe-worker-extended.service "$unit"
systemctl daemon-reload
systemctl enable --now acbe-worker-extended
ready 9094
install -m755 "$dir/new/acbe-api-server" "$api.next"
install -m644 deploy/systemd/93-extended-boards.conf "$feature"
systemctl daemon-reload
idle
api_changed=true
mv -f "$api.next" "$api"
systemctl restart acbe-api
ready 8088
ready 9094
cmp "/proc/$(systemctl show -p MainPID --value acbe-api)/exe" "$dir/new/acbe-api-server"
curl -fsS --max-time 8 -H 'X-ACBE-Extended: flash-v1' http://127.0.0.1:8088/v1/boards |
  jq -e '[.boards[] | select(.arch_pool == "extended")] | length == 6'
trap - ERR INT TERM
echo "Activated $version. Previous API: $dir/backup/acbe-api-server"
