#!/usr/bin/env bash
# Only explicitly selected, idle historical ACBE executables. No directory walks.
set -euo pipefail
umask 077
export LC_ALL=C
action=plan
case ${1:-} in
  --apply|--restore) action=$1; shift ;;
esac
[[ $EUID == 0 && $# -gt 0 ]] || {
  echo "usage (root): $0 [--apply] /absolute/release/file ... | --restore /absolute/file.MODE.SHA256.zst" >&2
  exit 2
}
cd /tmp
exec 9>/run/acbe-worker-roll.lock
flock -n 9
tmp=
trap 'if [[ -n $tmp ]]; then rm -f -- "$tmp"; fi' EXIT
trap 'exit 1' HUP INT TERM

allowed() {
  local modern='^/opt/acbe-releases/[a-f0-9]{12}/(api|worker|backup/acbe-(api-server|worker-(agent|stm32|extended))|((stm32-)?backup(-(extended|stm32))?\.[a-zA-Z0-9]{8}/previous))$'
  local legacy='^/root/acbe-(worker|api|ops|opt|wire|mega|stm32)-release-[a-zA-Z0-9]{8}/(previous|next|worker-agent|api-server|rollback/acbe-(api-server|worker-stm32))$'
  [[ $1 =~ $modern || $1 =~ $legacy ]]
}

idle() {
  local count
  count=$(runuser -u postgres -- psql -XAtq -v ON_ERROR_STOP=1 -d acbe -c \
    "SELECT count(*) FROM build_jobs WHERE status IN ('running','queued') OR created_at > now() - interval '5 minutes'")
  [[ "$count" == 0 ]] && awk '{exit !($1 < 2.5)}' /proc/loadavg || {
    echo 'Paused: busy or idle check unavailable' >&2
    exit 3
  }
}

sha() { sha256sum -- "$1" | cut -d' ' -f1; }
stamp() { stat -c '%d:%i:%s:%y:%z:%h:%a:%u:%g' -- "$1"; }
private_file() {
  [[ -f $1 && ! -L $1 && $(realpath -e -- "$1") == "$1" && $(stat -c %u:%g:%h -- "$1") == 0:0:1 ]]
}

restore() {
  local archive=$1 dest mode hash
  [[ $archive =~ ^(.*)\.(700|755)\.([a-f0-9]{64})\.zst$ ]]
  dest=${BASH_REMATCH[1]} mode=${BASH_REMATCH[2]} hash=${BASH_REMATCH[3]}
  allowed "$dest"
  private_file "$archive"
  [[ ! -e $dest && ! -L $dest ]]
  tmp=$(mktemp "$dest.restore.XXXXXXXX")
  zstd -qdc -- "$archive" > "$tmp"
  [[ $(sha "$tmp") == "$hash" ]]
  touch -r "$archive" "$tmp"
  chmod "$mode" "$tmp"
  sync "$tmp"
  ln -T -- "$tmp" "$dest"
  sync "$(dirname "$dest")"
  rm -- "$tmp"
  tmp=
  echo "restored $dest"
}

if [[ $action == --restore ]]; then
  [[ $# == 1 ]]
  restore "$1"
  exit 0
fi
command -v fuser go zstd >/dev/null
cutoff=$(($(date +%s) - 8*3600))
for src in "$@"; do
  allowed "$src"
  private_file "$src"
  before=$(stamp "$src")
  mode=$(stat -c %a "$src")
  [[ $mode =~ ^(700|755)$ && $(stat -c %Y "$src") -lt $cutoff ]]
  go version -m "$src" | grep -E '^[[:space:]]*path[[:space:]]+github\.com/ovoVHV/arduino-cloud-build-engine/cmd/(api-server|worker-agent)$' >/dev/null
  if fuser -s "$src"; then echo "in use: $src" >&2; exit 1; fi
  if grep -rFq -- "$src" /etc/systemd/system /etc/cron.d; then
    echo "configured: $src" >&2
    exit 1
  else
    [[ $? == 1 ]]
  fi
  if [[ $action == plan ]]; then
    echo "candidate $src"
    continue
  fi
  idle
  hash=$(sha "$src")
  dst="$src.$mode.$hash.zst"
  tmp=$(mktemp "$src.archive.XXXXXXXX")
  zstd -q -T1 -6 --check -c -- "$src" > "$tmp"
  [[ $(stat -c %s "$tmp") -lt $(stat -c %s "$src") ]]
  touch -r "$src" "$tmp"
  sync "$tmp"
  zstd -qdc -- "$tmp" | cmp - "$src"
  ln -T -- "$tmp" "$dst"
  rm -- "$tmp"
  tmp=
  sync "$(dirname "$dst")"
  [[ $(zstd -qdc -- "$dst" | sha256sum | cut -d' ' -f1) == "$hash" ]]
  idle
  if fuser -s "$src"; then echo "in use: $src" >&2; exit 1; fi
  [[ $(stamp "$src") == "$before" && $(sha "$src") == "$hash" ]]
  saved=$(( ($(stat -c %b "$src") - $(stat -c %b "$dst")) * 512 ))
  rm -- "$src"
  echo "archived $saved $dst"
done
