#!/usr/bin/env bash
# Installs and enables the production Phase-3A Arduino Cloud Build Engine stack
# (PostgreSQL + NATS JetStream + Stateless API Server + Multi-Pool 4-Slot Worker Agent)
# as managed systemd services tuned for a single 4C4G Linux host.
#
# Prerequisites:
#   - Precompiled binaries in $BIN_SRC: api-server, worker-agent, loadtest (optional)
#   - Arduino toolchain & Schema v2 fastpath prepared under $BASE (/opt/arduino-cloud-bench)
#   - PostgreSQL installed locally
#
# Usage:
#   BIN_SRC=/tmp/acbe-bins ACBE_LISTEN_ADDR=0.0.0.0:8088 bash deploy/scripts/install-single-node-4c4g.sh
set -euo pipefail

BASE="${BASE:-/opt/arduino-cloud-bench}"
BIN_SRC="${BIN_SRC:-/usr/local/bin}"
INSTALL_BIN="${INSTALL_BIN:-/usr/local/bin}"
DATA_ROOT="${DATA_ROOT:-/var/lib/acbe}"
ETC_DIR="${ETC_DIR:-/etc/acbe}"
LISTEN_ADDR="${ACBE_LISTEN_ADDR:-0.0.0.0:8088}"
MAX_COMPILES="${ACBE_MAX_COMPILES:-4}"
SLOTS_PER_POOL="${ACBE_SLOTS:-4}"
CORS_ORIGIN="${ACBE_CORS_ORIGIN:-*}"
NATS_VER="${NATS_VER:-v2.10.24}"

mkdir -p "$DATA_ROOT/storage" "$DATA_ROOT/bom" "$DATA_ROOT/nats" "$ETC_DIR" /dev/shm/arduino-jobs
chmod 700 "$ETC_DIR"

# 1. Install ACBE binaries atomically
for b in api-server worker-agent loadtest; do
  if [ -f "$BIN_SRC/$b" ]; then
    install -m 0755 "$BIN_SRC/$b" "$INSTALL_BIN/acbe-$b"
    echo "Installed $INSTALL_BIN/acbe-$b"
  fi
done

# 2. Ensure nats-server binary exists
if ! command -v nats-server >/dev/null 2>&1 && [ ! -x "$INSTALL_BIN/nats-server" ]; then
  echo "Downloading nats-server $NATS_VER..."
  TMPD="$(mktemp -d)"
  trap 'rm -rf "$TMPD"' EXIT
  curl -fsSL "https://github.com/nats-io/nats-server/releases/download/${NATS_VER}/nats-server-${NATS_VER}-linux-amd64.tar.gz" -o "$TMPD/nats.tgz"
  tar -xzf "$TMPD/nats.tgz" -C "$TMPD"
  install -m 0755 "$TMPD/nats-server-${NATS_VER}-linux-amd64/nats-server" "$INSTALL_BIN/nats-server"
fi
NATS_BIN="$(command -v nats-server || echo "$INSTALL_BIN/nats-server")"

# 3. Configure & start PostgreSQL (lean 4C4G memory profile)
systemctl enable --now postgresql

if [ -f "$ETC_DIR/env" ]; then
  # Reuse existing generated DB password on upgrade
  # shellcheck disable=SC1091
  source "$ETC_DIR/env"
fi
if [ -z "${ACBE_PG_PASSWORD:-}" ]; then
  ACBE_PG_PASSWORD="$(head -c 24 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | head -c 24)"
fi

su - postgres -c "psql -v ON_ERROR_STOP=1" <<SQL
DO \$\$
BEGIN
  IF NOT EXISTS (SELECT FROM pg_catalog.pg_roles WHERE rolname = 'acbe') THEN
    CREATE ROLE acbe LOGIN PASSWORD '${ACBE_PG_PASSWORD}';
  ELSE
    ALTER ROLE acbe WITH PASSWORD '${ACBE_PG_PASSWORD}';
  END IF;
END
\$\$;
SQL

if ! su - postgres -c "psql -tAc \"SELECT 1 FROM pg_database WHERE datname='acbe'\"" | grep -q 1; then
  su - postgres -c "createdb -O acbe acbe"
fi

# Ensure lean PostgreSQL memory & connection settings for 4C4G
PG_CONF_DIR="$(su - postgres -c "psql -tAc 'SHOW config_file'" | xargs dirname)/conf.d"
if [ -d "$PG_CONF_DIR" ]; then
  cat > "$PG_CONF_DIR/99-acbe-4c4g.conf" <<'PGCONF'
max_connections = 120
shared_buffers = 128MB
work_mem = 4MB
maintenance_work_mem = 32MB
effective_cache_size = 256MB
synchronous_commit = off
PGCONF
  systemctl reload postgresql || systemctl restart postgresql
fi

# 4. Write restricted environment file (never checked into git)
cat > "$ETC_DIR/env" <<ENVEOF
ACBE_PG_PASSWORD=${ACBE_PG_PASSWORD}
ACBE_POSTGRES_DSN=postgres://acbe:${ACBE_PG_PASSWORD}@127.0.0.1:5432/acbe?sslmode=disable
ACBE_NATS_URL=nats://127.0.0.1:4222
ACBE_ADDR=${LISTEN_ADDR}
ACBE_CORS_ORIGIN=${CORS_ORIGIN}
ACBE_STORAGE_BACKEND=local
ACBE_STORAGE_DIR=${DATA_ROOT}/storage
ACBE_BOM_DIR=${DATA_ROOT}/bom
ACBE_BASE_DIR=${BASE}
ACBE_TMP_BASE=/dev/shm/arduino-jobs
ACBE_ARCH_POOLS=avr,esp32_xtensa,esp32_riscv
ACBE_ESP32_CORES=4.0.0
ACBE_SLOTS=${SLOTS_PER_POOL}
ACBE_MAX_COMPILES=${MAX_COMPILES}
ENVEOF
chmod 600 "$ETC_DIR/env"

# 5. Write systemd unit files
cat > /etc/systemd/system/acbe-nats.service <<EOF
[Unit]
Description=Arduino Cloud Build Engine NATS JetStream Broker
After=network.target

[Service]
Type=simple
ExecStart=${NATS_BIN} -a 127.0.0.1 -p 4222 -js -sd ${DATA_ROOT}/nats
Restart=always
RestartSec=2
LimitNOFILE=65536
MemoryMax=256M

[Install]
WantedBy=multi-user.target
EOF

cat > /etc/systemd/system/acbe-api.service <<EOF
[Unit]
Description=Arduino Cloud Build Engine Control Plane API
After=network.target postgresql.service acbe-nats.service
Requires=postgresql.service acbe-nats.service

[Service]
Type=simple
EnvironmentFile=${ETC_DIR}/env
ExecStart=${INSTALL_BIN}/acbe-api-server -max-queue 500
Restart=always
RestartSec=2
LimitNOFILE=65536
MemoryMax=512M

[Install]
WantedBy=multi-user.target
EOF

cat > /etc/systemd/system/acbe-worker.service <<EOF
[Unit]
Description=Arduino Cloud Build Engine Multi-Pool Compiler Worker (4C4G Shared Gate)
After=network.target postgresql.service acbe-nats.service acbe-api.service
Requires=postgresql.service acbe-nats.service

[Service]
Type=simple
EnvironmentFile=${ETC_DIR}/env
ExecStartPre=/bin/mkdir -p /dev/shm/arduino-jobs
ExecStart=${INSTALL_BIN}/acbe-worker-agent -bwrap -cgroup -fastpath -require-tmpfs -require-precompiled -lease 60s -metrics-addr 127.0.0.1:9091
Restart=always
RestartSec=3
LimitNOFILE=65536

[Install]
WantedBy=multi-user.target
EOF

systemctl daemon-reload
systemctl enable acbe-nats acbe-api acbe-worker
systemctl restart acbe-nats
sleep 1
systemctl restart acbe-api
sleep 2
systemctl restart acbe-worker

# Wait for API ready
for i in $(seq 1 20); do
  if curl -fsS "http://127.0.0.1:${LISTEN_ADDR##*:}/healthz" >/dev/null 2>&1; then
    echo "ACBE_4C4G_STACK_ONLINE"
    systemctl --no-pager status acbe-nats acbe-api acbe-worker | grep -E "●|Active:"
    exit 0
  fi
  sleep 1
done
echo "ERROR: acbe-api did not become healthy in time" >&2
journalctl -u acbe-api -u acbe-worker -n 40 --no-pager >&2
exit 1
