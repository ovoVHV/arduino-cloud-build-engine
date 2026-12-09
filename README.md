# CK Arduino Studio (Arduino Cloud Build Engine)

面向 **Arduino C/C++** 生态的开源云端在线 IDE 与分布式固件构建引擎，全面支持 **AVR（`uno` / `nano` / `mega`）+ 全 6 款 ESP32 系列（`esp32` / `esp32s2` / `esp32s3` / `esp32c3` / `esp32c5` / `esp32c6`）共 9 块开发板**，内置 **132 个预装教学库** 与 **WebSerial 浏览器一键烧录 / 硬件复位 / 串口监视器**。

- **开源协议**：[MIT License](./LICENSE)
- **源码仓库**：<https://github.com/ovoVHV/arduino-cloud-build-engine>

> **阶段边界说明**：本分支（`feat/phase3a`）完成 **Phase-3A** 生产候选架构、代码实现与单机/本地多机模拟验证，保持 [`phase2-baseline/`](./phase2-baseline/) 冻结零改动。最终多机云环境生产验收属于 **Phase-3B**。

## 支持板型兼容矩阵（9 板全预编译）

| 板型（Base FQBN） | 架构池（`ArchPool`） | Core 版本 | 交付产物 | 字节级一致校验 & 在线实测（WiFi+WebServer / Wire / SPI） |
| --- | --- | --- | --- | --- |
| `arduino:avr:uno` | `avr` | Arduino AVR `1.8.8` | `firmware.hex` | `== PHASE2_GOLDEN`（`5,565 B`），在线 Wire 编译 **`0.46 s`** |
| `arduino:avr:nano` | `avr` | Arduino AVR `1.8.8` | `firmware.hex` | 与 `arduino-cli` 100% 字节一致（`atmega328` **`0.66 s`**、`atmega328old` 0 冷启动 **`0.71 s`**、`atmega168` 热编 **`0.58 s`**） |
| `arduino:avr:mega` | `avr` | Arduino AVR `1.8.8` | `firmware.hex` | 与 `arduino-cli` 100% 字节一致（`atmega2560` **`0.64 s`**、`atmega1280` 热编 **`0.63 s`**） |
| `esp32:esp32:esp32` | `esp32_xtensa` | ESP32 `4.0.0` | `firmware.merged.bin` | `== PHASE2_GOLDEN`（`1,120,672 B`），在线 WiFi+WebServer **`9.50 s`** |
| `esp32:esp32:esp32s2` | `esp32_xtensa` | ESP32 `4.0.0` | `firmware.merged.bin` | 与 `arduino-cli` 100% 字节一致（`1,012,896 B`），在线 WiFi+WebServer **`8.18 s`** |
| `esp32:esp32:esp32s3` | `esp32_xtensa` | ESP32 `4.0.0` | `firmware.merged.bin` | `== PHASE2_GOLDEN`（`1,087,536 B`），在线 WiFi+WebServer **`7.74 s`** |
| `esp32:esp32:esp32c3` | `esp32_riscv` | ESP32 `4.0.0` | `firmware.merged.bin` | `== PHASE2_GOLDEN`（`1,186,704 B`），在线 WiFi+WebServer **`2.59 s`** |
| `esp32:esp32:esp32c5` | `esp32_riscv` | ESP32 `4.0.0` | `firmware.merged.bin` | 与 `arduino-cli` 100% 字节一致（`1,210,688 B`），在线 WiFi+WebServer **`2.83 s`** |
| `esp32:esp32:esp32c6` | `esp32_riscv` | ESP32 `4.0.0` | `firmware.merged.bin` | 与 `arduino-cli` 100% 字节一致（`1,173,872 B`），在线 WiFi+WebServer **`2.81 s`** |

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

- **A8（百人并发编译上传生产加固、单机多池优先级门控与实机 100 人全链路压测）**：
  - [`internal/worker/gate.go`](./internal/worker/gate.go) & [`cmd/worker-agent/main.go`](./cmd/worker-agent/main.go) — 单机多架构池模式（`-pools avr,esp32_xtensa,esp32_riscv -max-compiles 4`）共享防饥饿优先级编译门控（`PriorityCompileGate`：`avr > esp32_riscv > esp32_xtensa`，等待超过 `15s` 自动防饥饿提权；缓存命中绕过门控 `~5ms` 直返），加上启动与周期性 `tmpfs` 孤儿目录清理（`CleanupStaleWorkDirs`）。
  - [`internal/api/server.go`](./internal/api/server.go) & [`internal/jobs/`](./internal/jobs/) — 浏览器/WebSerial 上传直连支持（CORS 预检、`X-Flash-Offset: 0x0`、`X-Firmware-Ext`、`GET /v1/boards` 实时队列水位、`queue_position` 排队位次、HTTP `429` 队列背压保护、排队期自适应降频 SSE 轮询与 PostgreSQL `pgxpool MaxConns=32`）。
  - [`cmd/loadtest/main.go`](./cmd/loadtest/main.go) & [`deploy/scripts/install-single-node-4c4g.sh`](./deploy/scripts/install-single-node-4c4g.sh) — 一键 4C4G `systemd` 生产部署脚本与百人并发端到端（`POST -> SSE -> 下载 -> SHA-256 逐字节校验`）压测工具。

- **A9（全 6 款 ESP32 系列扩展 + 零冷启动 Flash/分区表打包分离 + `gzip` 透明固件传输压缩）**：
  - [`internal/boards/boards.go`](./internal/boards/boards.go) & [`deploy/scripts/prepare-fastpath.sh`](./deploy/scripts/prepare-fastpath.sh) — 新增 `esp32:esp32:esp32s2`、`esp32:esp32:esp32c5`、`esp32:esp32:esp32c6`（总计 **7 板**，含各芯片专属 `core.a`、双层 PCH、`WiFi/Network/HTTPClient/NetworkClientSecure` 预编译静态库与全部 `39/39` 板载库离线预编译）。
  - [`internal/compiler/partitions.go`](./internal/compiler/partitions.go) & [`internal/compiler/espimage.go`](./internal/compiler/espimage.go) & [`internal/compiler/fastpath.go`](./internal/compiler/fastpath.go) — **编译期与打包期解耦**：修改 `FlashSize`（`2M/4M/8M/16M/32M`）、`FlashFreq`（`40/80`）、`PartitionScheme`（`huge_app`/`min_spiffs`/`no_ota` 等）及非 S3 `FlashMode` 时，**首次请求即 0 冷启动直接复用基础 `core.a` + 双层 PCH + 39 个预编译库**，在纯 Go 内毫秒级生成与 `esptool`/`gen_esp32part.py` 100% 字节一致的 `bootloader.bin`、`partitions.bin` 与 `.merged.bin`（实测全 6 颗 ESP32 首次耗时 **`1.08–5.93 s`** vs `arduino-cli` `53.7–71.9 s`，提速 **11–40×**；支持 C5/C6 统一地址空间 `.flash.appdesc`/`.dram0.bootdesc` 段序与 C6 专属 `80m=0x00` 频率编码）。
  - [`internal/api/server.go`](./internal/api/server.go) — `GET /v1/jobs/{id}/firmware` 对 `≥16 KiB` 固件支持 `Accept-Encoding: gzip` 实时流式 `gzip.BestSpeed` 压缩（附 `X-Uncompressed-Length` 与原始 `X-Firmware-SHA256`，实测 ESP32 `.merged.bin` 节省 **28%–45%** 出口带宽）。

- **A10（革命性 Split-Link Base+Overlay 分体链接架构 + 3 层超级 PCH）**：
  - [`internal/compiler/splitlink.go`](./internal/compiler/splitlink.go)、[`internal/compiler/espimage.go`](./internal/compiler/espimage.go)、[`internal/compiler/fastpath.go`](./internal/compiler/fastpath.go) & [`deploy/scripts/prepare-fastpath.sh`](./deploy/scripts/prepare-fastpath.sh) — 彻底击碎 ESP32 系列（尤其是 Xtensa `ld.bfd` 7–10s）单线程链接瓶颈：
    - 离线为全部 6 颗 ESP32 芯片预链接双档轻量化底座（`split/core` ~260–386 KiB、`split/wifi` ~1.09–1.27 MB），通过私有拷贝的 `sections.ld`（**零改动原 SDK**）预留 `+192 KiB` 虚拟 IROM 与 `+128 KiB` 虚拟 DROM（物理 Flash 0 空字节浪费），配合 `32 KiB` 静态 `__acbe_user_ram`（位于 `_heap_start` 之前）与 32 字节 `AcbeUserHeader` 跳板（自动搬运 `.data` 并执行用户 C++ `.init_array` 全局构造函数）；
    - 每次用户构建命中第 3 层超级 PCH（`iot_full.h.gch`：`Arduino+WiFi+HTTPClient+WebServer+Wire+SPI+Preferences`）并用 `ld --just-symbols=base.sym.elf` 仅链接用户 `.o` 与额外库（链接耗时从 **`10.49 s` 降至 `18–45 ms`**），在纯 Go 内无缝追加至底座唯一的 DROM/IROM 段尾部（严格保持原厂 Bootloader 要求的 `1-DROM + 1-IROM`，18/18 项通过 `esptool image-info` 校验和与哈希验签）；
    - 与 A9 自定义 Flash/分区表零冷启动完全叠加；遇到未内置的重型 IDF 驱动（如 BLE/Matter）或 `RTC_DATA_ATTR` 深睡段时，在**同一沙箱内直接复用已编好的 `.o` 自动回退 A9 全量链接**（零重复编译），同时保留 4 块 Phase-2 冻结板卡 `== PHASE2_GOLDEN` 回归模式。

- **A11（ESP32 全 19 项菜单配置支持 + 防冷启动风暴 `singleflight` + 安全库继承 + 百人全随机配置实测）**：
  - [`internal/boards/boards.go`](./internal/boards/boards.go) & [`internal/compiler/partitions.go`](./internal/compiler/partitions.go) — 完整覆盖 ESP32 Core `4.0.0` `boards.txt` 全 **19 项**官方配置菜单（`PartitionScheme`、`FlashMode`、`FlashFreq`、`FlashSize`、`CPUFreq`、`PSRAM`、`CDCOnBoot`、`USBMode`、`MSCOnBoot`、`DFUOnBoot`、`DebugLevel`、`LoopCore`、`EventsCore`、`ZigbeeMode`、`MatterNetwork` 及 4 项纯烧录参数 `UploadSpeed`/`UploadMode`/`EraseFlash`/`JTAGAdapter`），带按芯片合法性 Fail-Closed 校验与全部 7 个特例分区表文件名映射（`defaultffat`、`fatflash`、`rainmaker_4MB`、`storage_4MB`、`app5M_fat24M_32MB`、`app5M_little24M_32MB`、`app13M_data7M_32MB`）。
  - [`internal/compiler/fastpath.go`](./internal/compiler/fastpath.go) & [`internal/compiler/profile_materialize.go`](./internal/compiler/profile_materialize.go) — 自动剥离纯烧录项与各芯片默认值（Arduino IDE 传满 17 项默认配置直走 A10 1s Split-Link，0 冷启动）；高并发命中同一冷门编译级参数（如 `CDCOnBoot=cdc`、`PSRAM=opi`、`CPUFreq=80`）时通过 `singleflight` 合并为单次 2 核物化防止冷启动风暴；动态 Profile 自动安全继承离线预编译的 37–39 个底座板载库（精准剔除受 `CDC`/`PSRAM`/`EventsCore` 宏影响的极少数库），将 `esp32c3:CDCOnBoot=cdc` 与 `esp32s3:CDCOnBoot=cdc,PSRAM=opi`（N16R8）`WebServer` 首次构建耗时从 **`46–52 s` 压缩至 `6.3–12.6 s`**（4.2–7.3× 加速）。

- **A12（内嵌零 CDN 教学云 IDE + WebSerial 一键烧录器 + 13 大预装教学库 + Caddy HTTPS 反向代理）**：
  - [`internal/web/`](./internal/web/) & [`cmd/api-server/main.go`](./cmd/api-server/main.go) — 通过 Go `embed.FS` 将完整的暗色中文 Arduino 云 IDE 与 WebSerial 硬件烧录器直接内嵌进 `acbe-api-server` 单一二进制（**零外部 CDN 依赖**，国内课堂秒开）：内置官方 `esptool-js@0.7.1`（全 6 颗 ESP32 `0x0` `.merged.bin` 一键压缩烧录与硬复位）、纯 JS **AVR STK500v1** 烧录器（`arduino:avr:uno` `.hex` 一键烧录）、内置 **WebSerial 串口监视器**（烧录时自动释放/恢复串口）、多文件标签页、浏览器端 `crypto.subtle` SHA-256 烧录前验签、以及 6 套覆盖全 7 板与常用传感器的开箱示例模板。
  - [`internal/boards/options_schema.go`](./internal/boards/options_schema.go)、[`internal/api/libraries.go`](./internal/api/libraries.go) & [`internal/compiler/libcache.go`](./internal/compiler/libcache.go) — `GET /v1/boards` 扩展输出各芯片专属配置菜单 Schema 与一键硬件预设（如 S3 `N16R8`、C3 `SuperMini CDC`、`8MB Huge App`）；新增 `GET /v1/libraries` 暴露已装教学库目录（一键插入 `#include`）；修复 `libcache.go` 对传统 `architectures=avr` 跨平台库（如 `LiquidCrystal_I2C`）的低优先级兼容回退逻辑，与 `arduino-cli` 保持一致。
  - [`deploy/caddy/acbe.caddy.example`](./deploy/caddy/acbe.caddy.example) — 生产级 Caddy v2 HTTPS 反向代理模板（零缓冲 SSE `flush_interval -1`、`Permissions-Policy: serial=(self)` WebSerial 授权头、同时无缝兼容 DNS 直连自动 Let's Encrypt 与 Cloudflare 橙云 Flexible/Full 无重定向环路）。

- **A13（Split-Link 原生 `IRAM_ATTR`/`DRAM_ATTR` 中断支持 + 63 个第三方预装库 + 3 路并行/自动 `.a` 归档 + 分类库浏览器）**：
  - [`deploy/scripts/prepare-fastpath.sh`](./deploy/scripts/prepare-fastpath.sh)、[`internal/compiler/splitlink.go`](./internal/compiler/splitlink.go) & [`internal/compiler/splitlink_test.go`](./internal/compiler/splitlink_test.go) — 在全 6 颗 ESP32 底座的 `[_iram_start .. _iram_text_end)` 可执行区间内零成本预留 `8 KiB NOLOAD USER_IRAM`（与硬件 PMP/PMS 权限及堆区 100% 兼容、底座镜像 0 字节膨胀），并在纯 Go 拼接器中原生提取 `.iram1.*` 为标准可加载 IRAM 段、将 `.dram1.*` 纳入 `.data`（`25/25` 项 `esptool image-info` 全过，含全 6 颗芯片 `IRAM_ATTR+DRAM_ATTR` `356–498 ms` 与 `RTC_DATA_ATTR` 自动安全回退）；同时补齐 `split/core` 中 `SPI.transfer(void*, uint32_t)`、`Print::println(long, int)` 与 `sprintf`/`sscanf`/`strtol`/`strtod` 等高频保活符号（`esp32c5/wifi` 仍保持 `1,275 KiB < 1,280 KiB` 默认分区上限），让 `OneWire`/`DS18B20` 与 25+ 款 `Adafruit_BusIO`/`RTClib` 传感器库全线直走 **80 ms Overlay 链接**。
  - [`internal/compiler/libcache.go`](./internal/compiler/libcache.go) — 第三方库按需单飞预编译升级为 **3 路 POSIX 并行批处理**（`CPUQuota=300%` / `MemoryMax=2 GiB`），并对多目标文件库（`>4` 个 `.o`，如 `U8g2` 134 个文件、`NimBLE`、`IRremote`）自动打包为静态库 `.a`，让 `ld` 仅提取实际引用成员。
  - [`internal/web/static/`](./internal/web/static/) — 预装第三方教学库从 `13` 扩充至 **`63` 个**（连同 ESP32 `39` / AVR `4` 核心库合计 **100+ 库**，全部纳入 BoM v3 审计），新增侧边栏 **6 大分类筛选胶囊 + 实时计数 + `ESP32`/`AVR` 架构徽标**，新增 `IRAM_ATTR + NeoPixel` 与 `U8g2 + BME280` 示例模板。
  - **4C4G 线上实测（`no_cache=true`，零结果缓存全重编）**：`OLED + DS18B20`（ESP32 `huge_app`）从 `11.07 s` 降至 **`2.01 s`（5.5× 提速，`Split-Link (core)`）**；`MPU6050 + RTClib`（S3）从 `15.20 s` 降至 **`2.98 s`（5.1× 提速，`Split-Link (core)`）**；`IRAM_ATTR + DRAM_ATTR + NeoPixel`（S3）仅 **`0.66 s`（`Split-Link (core)`）**；`U8g2 + BME280`（C3，2.03 MB 头文件）从 `66.33 s` 降至 **`32.62 s`（2.0× 提速，`Split-Link (core)`，链接仅 `0.08 s`）**；`WiFi + WebServer + SSD1306 + DHT`（S3） **`3.26 s`（较早期 28.52 s 提速 8.7×）**；AVR Uno（`LCD_I2C + Servo + FastLED@3.7.8`） **`1.66 s`**。

- **A13.1（重型屏幕/WiFi/JSON 动态按需超集 PCH + 零分配头文件扫描缓存 + 库头文件宏传播）**：
  - [`internal/compiler/pchcache.go`](./internal/compiler/pchcache.go) & [`internal/compiler/fastpath.go`](./internal/compiler/fastpath.go) — 对非字库头文件 `≥ 64 KiB` 的重型第三方库（如 `U8g2`、`NimBLE-Arduino`、`IRremote`、`ArduinoJson`、`Adafruit_GFX`、`MD_Parola`）自动按 `tier (core/wifi) + 排序重型头文件 + 依赖内容 SHA-256` 构建 `singleflight` 共享 `.h.gch`（轻量传感器库 `DHT`/`BME280`/`OneWire` 不参与键分裂，跨草图直接复用；支持穿透 `#ifndef` 守卫的 1 跳提升，如 `SSD1306`/`ST7735`/`ILI9341` 共用同一份 `Adafruit_GFX` `.gch`；默认 **`3 GiB` LRU** 上限 + 5 分钟活跃保护；冷编大库时改为后台异步预热防 2m 超时；编译歧义错误自动无感回退静态 PCH）。
  - [`internal/compiler/preprocess.go`](./internal/compiler/preprocess.go) — 修复 `hasDefineBeforeInclude`：仅当 `#define`/`#undef` 或本地 `#include "..."` 出现在后续 `#include` **之前**才禁用 PCH，常见写在 `#include` 之后的 `#define PIN 4` 引脚宏全面解锁 PCH 加速。
  - [`internal/compiler/libcache.go`](./internal/compiler/libcache.go) — 消除 `38 MB u8g2_fonts.c` 每次构建被正则全量扫描 3 次的 **~16 s 纯 Go 开销**（零分配 `#` 前缀快跳 + 按 `size+mtime` 校验且 2 秒内文件强制重读的扫描/SHA-256 缓存）；先扫库头文件并将活跃能力宏（如 `U8x8lib.h` 的 `U8X8_HAVE_HW_SPI`/`U8X8_HAVE_HW_I2C`）传播到库 `.c`/`.cpp` 扫描，修复未显式写 `#include <Wire.h>` 时 `U8g2` 漏解析 `SPI`/`Wire` 的问题。
  - **单次实测（`no_cache=true`）**：`U8g2 + BME280`（C3）从 `66.33 s` → `32.62 s` → **`3.42 s`（较 A13 再提速 9.5×、总计 19.4×）**；`U8g2 + DHT`（C3，不写 `<Wire.h>`，复用同一 `core_U8g2` 超集 `.gch`） **`4.05 s`**；`WiFi + WebServer + U8g2 + ArduinoJson`（S3） **`7.80 s`**；`WiFi + MQTT + ArduinoJson`（S3） **`4.54 s`**；10/10 全部直走 `Split-Link`。

- **A13.2（产物/历史自动 GC + 小时级 `systemd` 定时器 + 全 7 板 368 库与 44 重型 PCH 离线预热）**：
  - [`cmd/acbe-gc/`](./cmd/acbe-gc/) & [`deploy/systemd/acbe-gc.{service,timer}`](./deploy/systemd/) — 纯 Go 垃圾回收工具（支持 `-dry-run`、默认 7 天作业/缓存 TTL + **`4 GiB` 固件存储上限** + `15 min` 活跃保护窗）：先清理过期终态 `build_jobs`（级联 `build_job_events`）与超限 `artifact_cache_index`（永不触碰 `queued`/`running`），再按 DB 实时引用集 Mark-and-Sweep 回收 `LocalStore` 孤儿固件、`.meta.json`、`.tmp`、空分片目录及过期单次构建 BoM，**fail-closed 永久保留全部环境级 BoM v3 清单**；通过 `acbe-gc.timer` 每小时低优先级（`Nice=15`、`IOSchedulingClass=idle`、`MemoryMax=256M`）自动运行。
  - [`deploy/scripts/prewarm-libraries.py`](./deploy/scripts/prewarm-libraries.py) — 可重复执行的一键预热工具（Phase A 预编译全 7 板第三方库 `.o`/`.a`，Phase B 2 路并行预热高频屏幕/WiFi/JSON/IR 动态超集 `.h.gch`）。线上已完成 **`368` 份第三方库缓存（仅占 `133 MiB`，全 7 板含 `U8g2` 134 文件、5 款 BLE ESP32 含 `NimBLE-Arduino` 189 文件）** 与 **`44 / 44` 份高频动态 PCH（占 `4.9 GiB`，配合 `ACBE_MAX_PCH_CACHE_MB=6144` 上限）**；跨板全新草图实测：`esp32s2` `U8g2+DHT` **`3.28 s`**、`esp32` `U8g2+BME280` **`4.32 s`**、`esp32s3` `WiFi+SSD1306+ArduinoJson` **`5.63 s`**、`esp32c6` `WiFi+U8g2+ArduinoJson` **`5.79 s`**、`avr` `U8g2+DHT+FastLED` **`10.37 s`**。

- **A14（全配置防降级加固：顶部变量/宏不误杀 PCH + 任意 `BoardOptions` 第三方库安全继承 + `RF24` 116× 修复 + 透明加速诊断）**：
  - [`internal/compiler/compat_accel.go`](./internal/compiler/compat_accel.go)、[`internal/compiler/compat_accel_test.go`](./internal/compiler/compat_accel_test.go) & [`internal/compiler/preprocess.go`](./internal/compiler/preprocess.go) — 精准识别前置 `#define`/`#undef` 与本地 `#include "..."`：学生常见写在 `#include` 顶部的 `int pin_led = 5;` 与普通引脚/常量宏（如 `#define led_pin 5`、`#define sensor_pin 4`）**继续 100% 命中 `Split-Link` + 动态 PCH**（实测 C3 `U8g2` **`4.93 s`**、ESP32 `8M/huge_app` `OLED+DS18B20` **`3.82 s`**）；真正出现在库头文件中的配置宏（如 `#define ARDUINOJSON_ENABLE_COMMENTS 1`）、下划线/系统前缀宏及前置本地头文件（`#include "mycfg.h"`）严格 fail-closed 跳过 PCH，遇编译歧义错误自动回退无 PCH 重试。
  - **任意 `BoardOptions` 第三方库安全继承**：当用户任意切换 `PSRAM=opi/qspi`、`CDCOnBoot=cdc`、`USBMode`、`CPUFreq`、`LoopCore`、`EventsCore`、`FlashMode`、`DebugLevel` 时，自动对比代码生成参数与敏感宏/符号（如 `CDCOnBoot` 查 `Serial`、`PSRAM` 查 `BOARD_HAS_PSRAM`/`ps_malloc`/`CONFIG_SPIRAM`、`CPUFreq` 查 `F_CPU`、`DebugLevel` 查 `ESP_LOG`/`log_`/`CORE_DEBUG_LEVEL`，Classic ESP32 `PSRAM=enabled` 因 `-mfix-esp32-psram-cache-issue` 强制拒绝），未受影响的第三方库 **0 ms 直接复用基础预热 `.o`/`.a`**（实测 S3 `N16R8 OPI+CDC+dio+16M` 直接继承 134 文件的 `libU8g2.a`，热编 **`9.92 s`**；C3 `CPUFreq=80` 因 `U8x8lib.cpp` 引用 `F_CPU` 精准触发安全重编；`DebugLevel=info` 直接继承 5 个库）。
  - [`internal/compiler/libcache.go`](./internal/compiler/libcache.go) & [`internal/compiler/fastpath.go`](./internal/compiler/fastpath.go) — 遵循 Arduino 1.0 规范取消 `utility/` 递归子目录扫描（排除 `RF24/utility/wiringPi` 等非 Arduino 平台源码），`RF24` 从 `104.4 s` `arduino-cli` 降至 **`0.90 s` `Split-Link`（116× 提速）**；修复 `library.properties` `includes=` 未校验文件存在导致外部头文件被错误劫持的 bug（如 `MD_MAX72XX` 声明 `includes=MD_MAX72xx.h,SPI.h`、`MD_Parola` 声明 `includes=MD_Parola.h,MD_MAX72xx.h,SPI.h`），现在不写 `#include <SPI.h>` 也能自动解析 `core:SPI`（`MD_MAX72xx` 直走 `Split-Link (core)`、AVR **`0.65 s`**；`MD_Parola` 仅 **`5.04 s`**）；每次构建日志透明输出 **`[pch=... libs=N(cache:X,inherit:Y,cold:Z) split=...]`**（降级全量链接时直接标出首个缺失符号如 `undef(...)`，彻底告别黑盒）。
  - [`internal/compiler/fastpath.go`](./internal/compiler/fastpath.go)、[`deploy/scripts/prepare-fastpath.sh`](./deploy/scripts/prepare-fastpath.sh) & [`deploy/scripts/prewarm-libraries.py`](./deploy/scripts/prewarm-libraries.py) — 修复 `compile_ms` 计时起点以完整涵盖冷物化与内部回退重试耗时（冷物化 `≥500ms` 同步输出透明日志）；扩充 12 套 ESP32 `Split-Link` 底座保活符号（`rmtInit`/`rmtWrite`/`rmtDeinit`、`xEventGroupSetBitsFromISR`、`__atomic_exchange_1`、`attachInterruptArg`、`tolower`、`random`、`operator delete[]`、`WiFiClient::remoteIP()`，`esp32c5/wifi` 仍保持 `1,275.3 KiB < 1,280 KiB`），实测 Classic ESP32 `IRAM_NeoPixel` **`1.12 s`**、`EspSoftwareSerial` S3/C3 **`2.00 s`**、`MD_Parola`（省略 `<SPI.h>`）**`2.99 s`** 全线晋级 `Split-Link (core)` 并通过 `esptool image-info` 验签；修复 ESP32-S3 QSPI PSRAM 菜单键值与 `boards.txt` 一致（`PSRAM=enabled`）；新增 Phase C 预物化全系高频 `CDCOnBoot`/`PSRAM`/`USBMode`/`CPUFreq` 动态 Profile（总计 **`27` 份**，热编 **`4.7–6.6 s`**）。
  - **基础/工业通讯库与 AVR Nano / Mega2560 扩充（`63 → 77` 个第三方库，`7 → 9` 块板，全 9 板 `604` 份预编译库缓存）**：新增 `arduino:avr:nano`（`atmega328` / `atmega328old` 0 冷启动 / `atmega168`）与 `arduino:avr:mega`（`atmega2560` / `atmega1280`），全 5 种变体与原生 `arduino-cli` 100% 字节一致且各预热 `62/62` 库零失败；在内置 `Wire`（I2C）、`SPI`、`HardwareSerial`（UART）、AVR `SoftwareSerial` 与已有 `ModbusMaster` 基础上，新增并全板预热 `modbus-esp8266`（RTU/TCP，移除同名冲突的 `ModbusRTU@2.1.1`）、`ModbusRTUSlave`（含 `ModbusADU`/`ModbusRTUComm`/`ModbusSlaveLogic`）、`EspSoftwareSerial`、`mcp_can`、`autowp-mcp2515`、`ESP32-TWAI-CAN`（ESP32 原生 CAN）、`CRC`、`PacketSerial`、`SerialTransfer` 以及 `ArduinoRS485`/`ArduinoModbus`（AVR 兼容）；实测热编：`ModbusMaster`（S3 `2.23 s` / AVR `0.82 s`）、`modbus-esp8266` RTU（S3 `2.21 s` / AVR `1.68 s`）、`ModbusRTUSlave`（C3 `0.95 s` / AVR `1.04 s`）、`EspSoftwareSerial`（S3 `4.16 s` / C3 `2.80 s`）、`mcp_can` 省略 `<SPI.h>`（S3 `2.96 s` / AVR `2.46 s`）、`autowp-mcp2515`（S3 `1.32 s` / AVR `0.72 s`）、`ESP32-TWAI-CAN`（S3 `7.18 s` / C3 `4.30 s`）、`CRC16+PacketSerial+SerialTransfer`（S3 `1.20 s` / AVR `0.73 s`）。

## 4C4G 实机百人同时不同代码编译 + 上传下载压测结果（`systemd` 常驻栈、0% 缓存、全链路 SHA-256 校验）

测试链路：`100` 个并发客户端同毫秒释放 -> `POST /v1/jobs` (`no_cache=true`) -> `GET /v1/jobs/{id}/events` (SSE) -> `GET /v1/jobs/{id}/firmware` -> 本地重算 SHA-256 核验与 100 份唯一性校验（全开 `bwrap + cgroup v2 + tmpfs + PostgreSQL + NATS JetStream + A5 本地不可变存储`）。

| 100 人同时不同代码压测场景（0% 缓存） | 成功率 / 唯一固件数 | 总耗时 / 吞吐 | Compile P50 / P95 | 端到端 E2E P50 / P95 / Max | 下载总量 / 峰值内存 |
| --- | --- | ---: | ---: | ---: | --- |
| **100 人 AVR 多库**（`Wire+SPI+EEPROM+SoftwareSerial`） | **100/100**（100 唯一） | **`20.98 s`**（`4.77/s`, `286/min`） | **`0.69 s` / `1.06 s`** | **`11.08 s` / `20.11 s` / `20.96 s`** | `1.21 MB` / `≤1.25 GB` |
| **100 人四板型混合课堂（A8 全量链接基线）**（50 AVR + 30 C3 + 10 ESP32 + 10 S3） | **100/100**（100 唯一） | **`98.90 s`**（`1.01/s`, `61/min`） | **`2.61 s` / `14.97 s`** | **整体 P50 `31.26 s`**（AVR P50 **`19.86 s`**） | `37.07 MB` / `1.20 GB` |
| **100 人全 ESP32-C3（A8 全量链接基线）**（50% 传感器 + 50% WebServer） | **100/100**（100 唯一） | **`112.33 s`**（`0.89/s`, `53/min`） | **`4.14 s` / `5.68 s`** | **`54.73 s` / `108.29 s` / `112.32 s`** | `75.91 MB` / `1.20 GB` |
| **100 人全 ESP32 Classic WiFi+HTTP+WebServer（A10 Split-Link + gzip）** | **100/100**（100 唯一） | **`45.14 s`**（**`2.22/s`, `133/min`**） | **`1.56 s` / `2.26 s`** | **`26.26 s` / `43.60 s` / `45.05 s`** | `117.8 MB -> 81.5 MB` / **`0.82 GB`** |
| **100 人全 7 板混合课堂 + 1/3 自定义 `8M/huge_app`（A10 Split-Link + gzip）** | **100/100**（100 唯一） | **`40.83 s`**（**`2.45/s`, `147/min`**） | **`1.66 s` / `2.42 s`** | **`17.75 s` / `38.71 s` / `40.68 s`** | `82.6 MB -> 56.0 MB` / **`0.81 GB`** |
| **100 人全 7 板 + 81 种随机多配置（含并发冷启动 `CPUFreq=80` + N16R8/CDC/PSRAM + 全随机 Flash/分区表，A11）** | **100/100**（100 唯一） | **`96.71 s`**（`1.03/s`, `62/min`） | **`1.33 s` / `11.26 s`** | **整体 P50 `54.06 s`**（AVR P50 **`4.57 s`**） | `78.1 MB -> 52.1 MB` / **`1.27 GB`** |
| **100 人重型屏幕+WiFi+JSON+传感器混合（25× `U8g2+BME280` C3 + 25× `WiFi+WebServer+SSD1306+DHT` S3 + 25× `OLED+DS18B20` ESP32 `huge_app` + 25× `WiFi+MQTT+ArduinoJson` S3，A13.1）** | **100/100**（100 唯一） | **`105.38 s`**（**`0.95/s`, `57/min`**） | **`4.04 s` / `6.97 s`** | **`64.51 s` / `100.75 s` / `105.27 s`** | PCH 占 `614 MB` / **`1.37 GB`** |
| **100 人全 9 板全混合（`uno×12 / nano×12 / mega×12` + 全 6 款 ESP32 `×64` + 多板参/N16R8/CDC/通讯/U8g2/多文件，0 回退、366/366 库复用，含 `27.9%` 宿主机 CPU steal）** | **100/100**（100 唯一） | **`171.10 s`**（`0.58/s`, `35/min`） | **`3.85 s` / `19.76 s`** | **`76.07 s` / `162.85 s` / `170.81 s`**（AVR 全部 **`≤79.39 s`**，80% **`≤120 s`**） | `39.4 -> 24.8 MB` / **`2.23 GB`** |

- A10/A11 开启 Split-Link 后，全程 **0 失败、0 SSE 断流、0 OOM、0 `tmpfs` 残留**；因为彻底绕开了 `xtensa-ld` 单次 400 MB 的链接内存峰值，4C4G 百人满载峰值内存大幅受控（纯 Split-Link 仅 **`0.81–0.82 GB`**，即使混入 81 种随机配置及并发冷启动物化也仅 **`1.27 GB / 3.89 GB（32.6%）`**）！

## 官方控制面 API 路由

| 方法与路径 | 说明 |
| --- | --- |
| `GET /` | 内嵌零 CDN Arduino 云 IDE、WebSerial 一键烧录器（ESP32 全系 + AVR Uno）与串口监视器 |
| `GET /v1/boards` | 查询支持板型、固件后缀、ESP32 WebSerial 烧录偏移（`0x0`）、各芯片配置菜单 Schema/预设与实时队列水位 |
| `GET /v1/libraries` | 查询已预装的第三方教学库目录（名称、版本、简介与主 `#include` 头文件） |
| `POST /v1/jobs` | 异步提交编译任务（支持 `Idempotency-Key` 幂等去重与 `no_cache: true` 零缓存构建），返回 `202 Accepted` |
| `GET /v1/jobs/{id}` | 查询任务状态、重试次数、固件摘要、Flash/RAM 占用与关联 URL |
| `GET /v1/jobs/{id}/events` | **SSE** 实时事件流，支持 `Last-Event-ID` / `?after_seq=` 断线重放，终态自动结束 |
| `GET /v1/jobs/{id}/firmware` | 经 A5 对象存储 **流式 SHA-256 与字节长度复验通过后** 才返回 `200 OK`（支持 `Accept-Encoding: gzip` 透明压缩并附 `X-Uncompressed-Length` / `X-Firmware-SHA256`）；发现篡改或截断自动失效缓存并返回 `502` |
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

## 开源协议

本项目基于 [MIT License](./LICENSE) 开源。
