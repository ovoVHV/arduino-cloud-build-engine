# CK Arduino Studio 产品运营中心 — 部署、备份与回滚手册

本文档记录 `/ops/` 产品运营中心与持久化运营分析架构的完整部署、日常备份、数据保留和应急回滚流程。

---

## 一、架构与数据流概要

- **数据层（PostgreSQL 15+）**：复用现有 `acbe` 库，通过幂等迁移 `internal/jobs/migrations/004_product_ops_analytics.sql` 新增 15 张去标识化统计与运营管理表，并对 `build_jobs`、`library_requests`、`studio_survey` 追加兼容列。
- **采集层（API Server `acbe-api`）**：
  - `POST /v1/telemetry` 接收前端批量轻量行为事件（限流 + 16KB 上限 + 严格字段白名单），非阻塞异步入队。
  - `POST /v1/jobs`、`GET /v1/jobs/{id}/firmware`、`POST /v1/survey`、`POST /v1/library-requests` 在服务端完成密码学流量分类与权威事件写入。
- **持久化与运维中心（Worker Agent `acbe-worker`）**：
  - 每个编译终态非阻塞写入永久表 `analytics_build_facts`，独立于 `build_jobs` 7 天 GC。
  - 每 60 秒采样宿主机 CPU / 内存 / 磁盘 / `/dev/shm` / 队列 / PG / NATS 状态写入 `analytics_worker_samples`，彻底消除 Worker 重启丢历史的问题。
  - 启动时自动幂等回填历史任务，并每 5 分钟刷新当日与昨日（北京时间）日汇总。
  - 私有回环监听 `ACBE_OPS_ADDR`（默认 `127.0.0.1:9092`），经反向代理以 `/ops/*` 对外提供认证后的产品运营中心与 CSV/Excel 导出。
- **自动回收（`acbe-gc`）**：
  - 删除过期 `build_jobs`（默认 7 天）**前**自动执行幂等回填，确保零任务遗漏。
  - 按期清理限期原始明细：`analytics_events`（默认 90 天）、`analytics_sessions`（默认 90 天）、`analytics_worker_samples`（默认 180 天）。
  - **永久保留**：`analytics_daily_rollups`、`analytics_hourly_rollups`、`analytics_build_facts`、`analytics_visitors`、`analytics_visitor_days`、`analytics_gc_runs`、`analytics_system_events`。

---

## 二、标准部署步骤（零停机最小影响）

### 1. 部署前全量备份数据库

```bash
mkdir -p /var/backups/acbe
sudo -u postgres pg_dump -d acbe | gzip > /var/backups/acbe/pre-deploy-$(date +%Y%m%d-%H%M%S).sql.gz
ls -lh /var/backups/acbe/
```

### 2. 在服务器编译三大二进制并备份旧版本

```bash
export PATH="/root/.local/go1.27.5/bin:$PATH"
cd /root/acbe-source
git fetch origin && git checkout main && git pull --ff-only

cp /opt/acbe/bin/api-server /opt/acbe/bin/api-server.bak
cp /opt/acbe/bin/worker-agent /opt/acbe/bin/worker-agent.bak
cp /opt/acbe/bin/acbe-gc /opt/acbe/bin/acbe-gc.bak

go build -o /opt/acbe/bin/api-server.new ./cmd/api-server
go build -o /opt/acbe/bin/worker-agent.new ./cmd/worker-agent
go build -o /opt/acbe/bin/acbe-gc.new ./cmd/acbe-gc
```

### 3. 按顺序平滑替换并重启服务

> **重要顺序**：务必先重启 `acbe-api`（启动时自动幂等执行 `004_product_ops_analytics.sql` 迁移），确认 `/readyz` 返回 `200` 后再重启 `acbe-worker`！

```bash
mv /opt/acbe/bin/api-server.new /opt/acbe/bin/api-server
systemctl restart acbe-api
curl -sf http://127.0.0.1:8088/readyz && echo " API READY"

mv /opt/acbe/bin/worker-agent.new /opt/acbe/bin/worker-agent
mv /opt/acbe/bin/acbe-gc.new /opt/acbe/bin/acbe-gc
systemctl restart acbe-worker
curl -sf http://127.0.0.1:9091/readyz && echo " WORKER READY"
```

### 4. 部署后复核

```bash
systemctl status acbe-api acbe-worker acbe-gc.timer --no-pager
journalctl -u acbe-worker -n 40 --no-pager | grep analytics
sudo -u postgres psql -d acbe -c "SELECT traffic_class, count(*) FROM analytics_build_facts GROUP BY 1;"
```

---

## 三、数据保留与每日定时备份建议

建议在服务器配置每日凌晨 03:30 北京时间自动逻辑备份（保留 14 天滚动备份）：

```bash
# /etc/cron.d/acbe-pg-backup
30 3 * * * root mkdir -p /var/backups/acbe && sudo -u postgres pg_dump -d acbe | gzip > /var/backups/acbe/acbe-$(date +\%Y\%m\%d).sql.gz && find /var/backups/acbe -name 'acbe-*.sql.gz' -mtime +14 -delete
```

恢复演练（务必在临时库验证，不要直接覆盖生产库）：

```bash
sudo -u postgres createdb -O acbe acbe_restore_check
gunzip -c /var/backups/acbe/acbe-YYYYMMDD.sql.gz | sudo -u postgres psql -v ON_ERROR_STOP=1 -d acbe_restore_check >/dev/null
sudo -u postgres psql -d acbe_restore_check -c "SELECT count(*) FROM analytics_build_facts;"
sudo -u postgres dropdb acbe_restore_check
```

---

## 四、应急回滚手册

### 场景 A：仅回滚程序二进制（保留新表数据，推荐）

迁移 `004_product_ops_analytics.sql` 对旧版完全向前兼容（新增表与带默认值的列不会破坏旧代码）。如需快速回到上一版本：

```bash
cp /opt/acbe/bin/api-server.bak /opt/acbe/bin/api-server
cp /opt/acbe/bin/worker-agent.bak /opt/acbe/bin/worker-agent
cp /opt/acbe/bin/acbe-gc.bak /opt/acbe/bin/acbe-gc
systemctl restart acbe-api acbe-worker
```

### 场景 B：彻底回滚数据库架构变更

若确认需要彻底移除本次新增的统计与运营表（**保留 `build_jobs`、`studio_survey`、`library_requests`、`ops_sessions` 原有数据**）：

```bash
# 1. 先回滚并重启旧版二进制（同场景 A）
# 2. 执行专用回滚脚本
sudo -u postgres psql -v ON_ERROR_STOP=1 -d acbe -f /root/acbe-source/deploy/scripts/rollback-ops-analytics.sql
```
