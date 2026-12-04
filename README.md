# Arduino Cloud Build Engine

面向 **Arduino C/C++** 生态的云端分布式固件构建引擎，首批核心冻结支持 **AVR + ESP32 / ESP32-S3 / ESP32-C3**。

> **阶段边界说明**：本分支（`feat/phase3a`）完成 **Phase-3A** 生产候选架构、代码实现与单机/本地多机模拟验证，保持 [`phase2-baseline/`](./phase2-baseline/) 冻结零改动。最终多机云环境生产验收属于 **Phase-3B**。

## 冻结兼容矩阵

| 板型（Base FQBN） | 架构池（`ArchPool`） | Core 版本 | 交付产物 | Phase-2 黄金字节一致回归 |
| --- | --- | --- | --- | --- |
| `arduino:avr:uno` | `avr` | Arduino AVR `1.8.8` | `firmware.hex` | 已实机验证（`5,565 B`） |
| `esp32:esp32:esp32` | `esp32_xtensa` | ESP32 `4.0.0` | `firmware.merged.bin` | 已实机验证（`1,120,672 B`） |
| `esp32:esp32:esp32s3` | `esp32_xtensa` | ESP32 `4.0.0` | `firmware.merged.bin` | 已实机验证（`1,087,536 B`） |
| `esp32:esp32:esp32c3` | `esp32_riscv` | ESP32 `4.0.0` | `firmware.merged.bin` | 已实机验证（`1,186,704 B`） |

## 仓库目录与里程碑映射

- [`phase2-baseline/`](./phase2-baseline/) — **Phase-2 冻结基线（只读）**：1,000 份独立 AVR + 125 份独立 ESP32 WiFi+HTTP 零缓存压测源码、优化配置与报告。
- **A0（编译内核与隔离）**：
  - [`internal/boards/`](./internal/boards/) — 冻结板型矩阵、选项白名单、源码文件与路径穿越校验。
  - [`internal/sandbox/`](./internal/sandbox/) — `bubblewrap` 沙箱、`systemd-run --scope` cgroup v2 资源硬限、256 KiB 有界日志流（`BoundedLogWriter`）。
  - [`internal/compiler/`](./internal/compiler/) — 独立无状态 `Runner`（含 `JobID`/输入纵深复核、排他 `os.Mkdir` 防误删、`statfs` `tmpfs` 强校验），完整保留 Phase-2 `build_cache.extra_paths` 与 `--jobs 1` 优化语义。
- **A1 / A1.1（Fail-Closed BoM v3 与四板型黄金回归）**：
  - [`internal/bom/`](./internal/bom/) — Fail-Closed Schema v3 清单采集器（覆盖工具链、核心源码、变体、SDK Flags/Linker/Archives、核心及第三方库逐文件哈希、`library_audit_policy` 与 `library_excluded_dirs` 自声明）与不可变 create-only `Store`（`os.Link` + 每次读取磁盘全量重算验签）。
  - [`testdata/phase2_regression_golden.json`](./testdata/phase2_regression_golden.json) & [`cmd/a1-verify/`](./cmd/a1-verify/) — 四板型 Phase-2 黄金固件名/字节数/SHA-256 严格回归工具。
- **A5（流式验签不可变对象存储）**：
  - [`internal/storage/`](./internal/storage/) — `Store`（`Put`/`Get`/`Head`）、流式 `VerifiedReadCloser`、本地不可变 `LocalStore`、AWS SigV4 签名与 **AWS S3 / 阿里云 OSS / MinIO** 兼容适配器（O(1) 内存流式落盘、`If-None-Match: *` + `x-oss-forbid-overwrite: true` 防覆盖、412/409 并发幂等收敛、截断/篡改自动触发缓存失效）。
- **A2（分布式控制面与官方 API）**：
  - [`internal/jobs/`](./internal/jobs/) — PostgreSQL DDL 迁移（`build_jobs`、`build_job_events`、`artifact_cache_index`）、带 `lease_token` 围栏的状态机、`PostgresRepository`（`pgx/v5` + `FOR UPDATE SKIP LOCKED`）与 `MemoryRepository`、租约过期崩溃恢复 `RecoverySweeper`。
  - [`internal/queue/`](./internal/queue/) — 按架构池隔离的队列抽象（`acbe.jobs.avr` / `acbe.jobs.esp32_xtensa` / `acbe.jobs.esp32_riscv`），含真实 NATS JetStream 拉取消费与内存测试 Broker。
  - [`internal/metrics/`](./internal/metrics/) — Prometheus 0.0.4 指标注册表（排队/编译/端到端耗时及下载字节 **Histogram** + Counter + Gauge）。
  - [`internal/api/`](./internal/api/) & [`cmd/api-server/`](./cmd/api-server/) — 无状态控制面服务（零本地编译进程）。
- **A3（独立多架构 Worker Agent）**：
  - [`internal/worker/`](./internal/worker/) & [`cmd/worker-agent/`](./cmd/worker-agent/) — 按单架构池运行的独立 Worker（启动 Fail-Closed BoM 审计、租约心跳续期与失租即时中止编译、流式验签缓存命中/损坏回退重编、`no_cache` 零缓存直编、SSE 日志推送、固件与 BoM 不可变入库）。
- **A4（多架构瘦身镜像与本地多机模拟）**：
  - [`deploy/docker/`](./deploy/docker/) — `Dockerfile.api` 与三套按架构裁剪的瘦身 Worker Dockerfile（`worker-avr`、`worker-esp32-xtensa`、`worker-esp32-riscv`）。
  - [`deploy/scripts/prepare-worker-env.sh`](./deploy/scripts/prepare-worker-env.sh) & [`deploy/scripts/prepare-fastpath.sh`](./deploy/scripts/prepare-fastpath.sh) — 保留全部 Phase-2 优化、裁剪无关芯片工具链/SDK 并离线预生成快路径 Profile 与复合 PCH（`wifi_http.h.gch`）。
  - [`deploy/docker-compose.yml`](./deploy/docker-compose.yml) & [`deploy/prometheus.yml`](./deploy/prometheus.yml) — 一键本地启动 PostgreSQL + NATS JetStream + MinIO + API + 3 架构 Worker 池 + Prometheus。
- **A6 / A7（全场景预编译快路径引擎 + 双层 PCH + 纯 Go ESP32 打包）**：
  - [`internal/compiler/espimage.go`](./internal/compiler/espimage.go) — 纯 Go 实现 ESP32 / ESP32-S3 / ESP32-C3 `elf2image`（支持自定义 `FlashMode`/`FlashFreq`/`FlashSize`）+ `merge-bin`（~30 ms，与 `esptool v5.3.1` 逐字节一致，消除每次 ~2.3s 的 PyInstaller/Python 开销）。
  - [`internal/compiler/libcache.go`](./internal/compiler/libcache.go) — 全场景库注册与预编译缓存：支持全部内置库（AVR `4/4`、ESP32/S3/C3 `39/39` 全部离线预编译）与任意 `user/libraries/*` 第三方库（首次沙箱内单飞按需预编译，按 BoM 内容 SHA-256 寻址持久化，后续不同用户代码 0ms 复用，改 `.hpp` 立即失效）；支持 `#ifdef`/`#ifndef`/`#if defined()` 条件解析与 Arduino DFS 依赖解析。
  - [`internal/compiler/preprocess.go`](./internal/compiler/preprocess.go) — 多 `.ino` 拼接、多文件 `.cpp`/`.c`/`.h`/`.hpp` 编译、以及基于内置 `arduino-ctags`（~5ms）的 `.ino` 函数原型自动生成（支持前置调用、默认参数与 `static` 函数）。
  - [`internal/compiler/profile_materialize.go`](./internal/compiler/profile_materialize.go) & [`internal/compiler/fastpath.go`](./internal/compiler/fastpath.go) — Schema v2 通用快路径执行器：双层 PCH（`core.h.gch` + `wifi_http.h.gch`）、自定义 `BoardOptions`（如 `PartitionScheme=huge_app,FlashMode=qio`）首次自动物化并持久化动态 Profile、明确用户语法错误 `<400ms` 快速直返、以及任意未识别场景透明回退标准 `arduino-cli`；全部静态快路径资产纳入 BoM v3 `fast_path_assets` 严格审计。

## 4C4G 单机零缓存实测性能（开启 A7 全场景预编译快路径 + `bwrap` + `cgroup v2` + `tmpfs`）

### 1. 标准单文件与 Phase-2 黄金回归（0% 缓存、全不同代码）

| 板型（0% 缓存、全不同代码） | Phase-2 基线 4C4G | **A6/A7 快路径 4C4G 实测** | 4C4G 提速 | 饱和 Compile P50 / P95 | 黄金一致性 |
| --- | ---: | ---: | ---: | ---: | --- |
| `arduino:avr:uno` | `1.43 次/s` | **`6.45 次/s`（387/min，单次 0.47s）** | **4.5× 吞吐** | **`0.58 s` / `0.85 s`** | `== PHASE2_GOLDEN` |
| `esp32:esp32:esp32c3` (WiFi+HTTP) | `0.145 次/s` | **`0.94 次/s`（56/min，单次 3.35s）** | **6.5× 吞吐** | **`4.27 s` / `5.08 s`** | `== PHASE2_GOLDEN` |
| `esp32:esp32:esp32` (WiFi+HTTP) | `0.108 次/s` | **`0.23 次/s`（14/min，单次 12.60s）** | **2.1× 吞吐** | **`16.96 s` / `19.32 s`** | `== PHASE2_GOLDEN` |
| `esp32:esp32:esp32s3` (WiFi+HTTP) | `36.35 s` 单次 | **`12.75 s` 单次** | **2.9× 单次** | — | `== PHASE2_GOLDEN` |

### 2. 真实复杂多库、第三方库、多文件与自定义板参（0% 缓存、全不同代码）

| 复杂真实场景（全不同代码、0% 缓存） | 原生 `arduino-cli` | **A7 全场景预编译 4C4G 实测** | 实测提速 / 结论 |
| --- | ---: | ---: | --- |
| **AVR 多库 4 槽饱和** (`Wire+SPI+EEPROM+SoftwareSerial`, 40/40) | 单次 `3.66–5.28 s` | **`5.96 次/s`（357/min），P50 `0.63 s` / P95 `0.82 s`** | **7.2× 单次，100% 字节一致** |
| **ESP32-C3 多库 WebServer 4 槽饱和** (`WiFi+WebServer+Wire+SPI+Preferences+LittleFS`, 20/20) | 单次 **`124.20 s`** | **`0.91 次/s`（55/min），P50 `4.34 s` / P95 `4.96 s`** | **~26× 单次提速** |
| **ESP32 多库 WebServer 4 槽饱和** (`WiFi+WebServer+Wire+SPI+Preferences+LittleFS`, 12/12) | 单次 **`126.66 s`** | **`0.19 次/s`（12/min），P50 `19.35 s` / P95 `25.04 s`** | **~9× 单次提速，P95 < 30s** |
| **全新第三方 `.cpp+.hpp` 库** (`AcbeDynamicSensor` + `Wire`) | 每次全量重编 | AVR **`0.52–0.58 s`** / ESP32-C3 **`1.71–1.77 s`** | **自动按需预编译 + `.hpp` 改即失效** |
| **多文件工程** (`.ino+tab2.ino+.cpp+.c+.h` + `#ifdef` + 前置函数) | 强制回退 CLI | AVR **`0.46 s`**（字节一致）/ ESP32-C3 **`2.84 s`** | **0 回退直走 FastPath** |
| **自定义 `BoardOptions`** (`huge_app,FlashMode=qio,FlashSize=4M`) | 强制回退 CLI | 动态物化后多库直走 FastPath **`4.0–7.4 s`** | **全板型选项支持** |
| **常见语法错误直返**（缺 `;` 等） | 失败后回退 CLI `~15 s` | AVR **`121 ms`** / ESP32-C3 **`285 ms`** / ESP32 **`296 ms`** | **~40× 更快报错反馈** |

## 官方控制面 API 路由

| 方法与路径 | 说明 |
| --- | --- |
| `POST /v1/jobs` | 异步提交编译任务（支持 `Idempotency-Key` 幂等去重与 `no_cache: true` 零缓存构建），返回 `202 Accepted` |
| `GET /v1/jobs/{id}` | 查询任务状态、重试次数、固件摘要、Flash/RAM 占用与关联 URL |
| `GET /v1/jobs/{id}/events` | **SSE** 实时事件流，支持 `Last-Event-ID` / `?after_seq=` 断线重放，终态自动结束 |
| `GET /v1/jobs/{id}/firmware` | 经 A5 对象存储 **流式 SHA-256 与字节长度复验通过后** 才返回 `200 OK`；发现篡改或截断自动失效缓存并返回 `502` |
| `POST /v1/jobs/{id}/cancel` | 取消非终态任务（触发运行中 Worker 失租熔断） |
| `GET /v1/bom/{digest}` | 查询并现场密码学重算验签 Schema v3 BoM 清单（支持 `build_hash` 与 `environment_digest`） |
| `GET /metrics` | Prometheus 0.0.4 指标暴露（含队列等待、编译耗时、端到端耗时、下载大小 Histogram） |
| `GET /healthz`, `GET /readyz` | 存活与就绪探针 |

## 本地测试与多机模拟

```bash
# 运行全部单元测试与静态检查（含并发、篡改、截断、崩溃恢复与 BoM 缓存失效测试）
go test -count=1 ./...
go test -race -count=1 ./...
go vet ./...

# Linux 实机全链路验证（真实 arduino-cli + bwrap + cgroup v2 + tmpfs + Phase-2 黄金一致）
ACBE_LIVE_BASE=/opt/arduino-cloud-bench go test -v ./internal/worker -run TestLiveDecoupledAPIAndWorkerPhase2Parity

# 本地多机分布式拓扑模拟（PostgreSQL + NATS JetStream + MinIO + API + 3 架构 Worker 池 + Prometheus）
docker compose -f deploy/docker-compose.yml up --build
```
