# Phase-3B Operations, Rollback & Cross-Host Gate Runbook

This runbook captures the operational constraints, process-level concurrency budgeting, safe rollback procedures, and cross-host verification gates established during Phase-3B validation.

---

## 1. Worker Concurrency Budget (`-max-compiles` Is Process-Local!)

> **CRITICAL:** `-max-compiles` (`ACBE_MAX_COMPILES`) enforces a **per-process** compile gate (`PriorityCompileGate`), **NOT** a host-wide or cluster-wide shared lock across separate `acbe-worker-agent` OS processes.

When running multiple `acbe-worker-agent` processes on the same physical/virtual host (e.g., blue-green deployments or multi-instance systemd templates), always budget:

```text
SUM(max_compiles of all co-located worker processes) <= host_vCPU
```

| Deployment Topology | Worker Processes on Host | `-slots` / pool | `-max-compiles` per Worker | Effective Host Compile Cap | Notes |
| :--- | :---: | :---: | :---: | :---: | :--- |
| **Single-node 4C4G (Production)** | 1 (`acbe-worker`) | `4` | `4` | `4` | Single shared gate across `avr,esp32_xtensa,esp32_riscv` |
| **Single-node 4C4G (Dual-Worker Pre-Prod)** | 2 (`worker-A`, `worker-B`) | `2` | `2` each (`2 + 2`) | `4` | Verified 60-job burst (Queue P95 `31.37s`) and 140-job backlog (100% success, Peak RAM `1.07 GiB`). **Reference canary baseline only, not an SLA commitment under sustained load.** |
| **Multi-Host Cluster (4C8G per Worker Node)** | 1 per Worker VM | `4` | `4` per VM | `4 × N_workers` | Dedicated hosts eliminate co-located tmpfs and CPU contention |

---

## 2. Rolling Upgrade Procedure (Zero Job Loss)

1. **Snapshot PostgreSQL schema & metadata before touching binaries:**
   ```bash
   sudo -u postgres pg_dump -d acbe > /var/backups/acbe/pre_upgrade_$(date +%Y%m%d_%H%M%S).sql
   ```
2. **Stage versioned binaries** under `/opt/acbe-releases/<git_sha>/` and verify checksums before switching symlinks or `/usr/local/bin/`.
3. **Upgrade Workers one-by-one (never all at once):**
   - Send `SIGTERM` to Worker A (`systemctl stop` or process signal); wait for graceful exit (in-flight builds interrupted by shutdown are automatically requeued onto the surviving Worker B).
   - Start Worker A on the new release and wait until `GET http://<workerA>:9091/healthz` returns `HTTP 200` (includes startup BoM v3 audit).
   - Repeat for Worker B once Worker A is serving live builds.
4. **Upgrade Control Plane API (`acbe-api-server`):**
   - Single-API node: swap binary and restart (`~170–200 ms` switchover window).
   - Multi-API cluster behind LB/Caddy: drain one API replica from upstream healthchecks (`/readyz`), upgrade, wait for `HTTP 200 /readyz`, then rotate the remaining replica(s).

---

## 3. Safe Rollback Procedure (CRITICAL Rule for Pre-`d242e51` Binaries!)

> **P1 ROLLBACK CONDITION:**
> PID-scoped tmpfs isolation (`<tmpBase>/w-<pid>/` + dead-PID reaper `CleanupDeadWorkerDirs`) was introduced in commit **`d242e51`**.
> Earlier releases (**`<= f43f43b`**) call `runner.CleanupStaleWorkDirs(0)` directly on the root `-tmp` directory at startup.
>
> **If you roll back two or more co-located Worker processes to `f43f43b` (or any earlier release), you MUST assign a distinct `-tmp` directory to EACH rolled-back Worker process!**
> Failing to do so causes the second rolled-back Worker to wipe the first rolled-back Worker's active compile workspaces on startup (`bwrap: Can't find source path ... No such file or directory`).

### Mandatory Rollback Steps (Rolling Back to `<= f43f43b`)

1. **Ensure distinct per-worker tmpfs roots exist before rolling back Workers:**
   ```bash
   mkdir -p /dev/shm/arduino-jobs-workerA /dev/shm/arduino-jobs-workerB
   ```
2. **Roll back API server(s) first** (all migrations in `001_phase3a_jobs.sql` are additive and backward-compatible with `f43f43b`):
   - Swap `/usr/local/bin/acbe-api-server` to the previous release, restart, and confirm `GET /readyz` returns `HTTP 200`.
3. **Roll back Workers one-by-one with isolated `-tmp` flags:**
   - Stop `worker-B (new)` -> start `worker-B (f43f43b)` with **`-tmp /dev/shm/arduino-jobs-workerB`** -> wait for `/healthz == 200`.
   - Stop `worker-A (new)` -> start `worker-A (f43f43b)` with **`-tmp /dev/shm/arduino-jobs-workerA`** -> wait for `/healthz == 200`.
4. **Verify post-rollback invariants:**
   - `GET /readyz` returns `HTTP 200` on every API replica.
   - `SELECT COUNT(*) FROM job_dispatch_outbox;` drains to `0`.
   - Every accepted job before, during, and after rollback completes `succeeded` and firmware download passes SHA-256 verification.

---

## 4. Phase-3B Round 2 Cross-Host Pre-Production Gate (Before Production Traffic Expansion)

Single-host classroom traffic may continue running on the verified single-node deployment. **Expanding formal multi-host production traffic remains NO-GO until all 4 cross-host gates pass on the target multi-node topology:**

1. **Shared Persistent Object Storage Cutover**: All API replicas and Worker hosts point to the same persistent S3-compatible backend (e.g., dedicated MinIO / R2 / OSS; `ACBE_STORAGE_BACKEND != local`).
2. **Cross-API Historical & New Firmware Verification**: Any API replica (`api-1`, `api-2`) can verify SHA-256 and serve `HTTP 200` downloads for both historical pre-upgrade and newly compiled post-upgrade firmwares stored in object storage.
3. **Cross-Host Network Partition Recovery**: Inject real host-to-host packet drop / firewall cut between Worker host ↔ PostgreSQL/NATS; confirm zero lost jobs, no permanently stuck `queued` rows, and automatic recovery upon heal.
4. **SSE Reconnect During API Replica Switchover**: While browser/client SSE streams (`/v1/jobs/{id}/events?queue_progress=1`) are active, drain/restart the serving API replica and confirm clients reconnect with `Last-Event-ID` without losing terminal completion status or queue progress.
