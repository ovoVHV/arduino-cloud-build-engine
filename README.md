<div align="center">

# CK Arduino Studio

**开源云端 Arduino C/C++ Web IDE 与高并发隔离固件构建引擎**

*打开浏览器即可编写多文件工程、热切 ESP32 双内核、云端隔离编译，并通过 WebSerial 一键烧录、硬件复位与串口调试。*

[![Go Version](https://img.shields.io/badge/Go-1.22%2B-00ADD8?logo=go&logoColor=white)](./go.mod)
[![License: MIT](https://img.shields.io/badge/License-MIT-10B981.svg)](./LICENSE)
[![Boards](https://img.shields.io/badge/Boards-9%20(AVR%20%2B%20ESP32)-2563EB)](#支持的开发板9-款)
[![ESP32 Cores](https://img.shields.io/badge/ESP32%20Core-3.3.13%20%7C%204.0.0-6366F1)](#支持的开发板9-款)
[![Libraries](https://img.shields.io/badge/Pre--installed%20Libs-132-F59E0B)](#支持的开发板9-款)
[![Live Demo](https://img.shields.io/badge/Live%20Demo-goodicc.shop-0D9488)](https://goodicc.shop)

[在线体验](https://goodicc.shop) · [核心特性](#核心特性) · [系统架构](#系统架构) · [实测性能](#实测性能4c4g-单机) · [快速开始](#快速开始) · [HTTP / SSE API](#http--sse-api) · [架构边界](./docs/ARCHITECTURE.md) · [完整压测](./docs/BENCHMARKS.md)

</div>

---

## 简介

**CK Arduino Studio**（原名 `Arduino Cloud Build Engine`）面向嵌入式课堂教学、创客实验与多用户在线构建场景，解决本地安装工具链体积庞大、板卡包拉取失败、第三方库版本冲突以及机房电脑配置不足等问题：

- **对学生与开发者**：打开支持 WebSerial 的浏览器（Chrome / Edge）即可开写，免装本地 IDE、免配板卡包；支持多文件 `.ino / .h / .cpp` 编辑、一键插入预装库、实时查看全站编译队列，并直接在浏览器中烧录、硬件复位和查看串口日志。
- **对运维与平台集成方**：控制面（API）与编译执行面（Worker）彻底解耦，基于 **PostgreSQL 事务 Outbox + NATS JetStream + 对象存储（本地 / S3 / MinIO / OSS）+ `bubblewrap` / `cgroup v2` / `tmpfs`**，既可在单台 **4C4G** 主机上稳定承接百人课堂并发，也支持按架构池（AVR / ESP32 RISC-V / ESP32 Xtensa）横向扩展。

> **分支与冻结基线说明**：[`phase2-baseline/`](./phase2-baseline/) 为 Phase-2 只读冻结基线。当前最新完整代码与在线演示版本位于 **`feat/phase3a`** 分支。

---

## 核心特性

### 1. 零外部 CDN 依赖的 Web IDE 与 WebSerial 烧录
- **开箱即用编辑器**：通过 Go `embed.FS` 打包进单个二进制，内置暗色 / 亮色主题、Arduino C++ 语法高亮、多文件工程管理、示例模板，以及 **点击 GCC 报错行直跳对应源码行**。
- **ESP32 双内核一键热切换**：支持 **`esp32:esp32@3.3.13`**（ESP-IDF 5.5，保留经典 `BLEDevice` / `BLEServer` / `FastLED` 等生态库兼容）与 **`esp32:esp32@4.0.0`**（ESP-IDF 6，新版 BLE 与 Matter）在顶栏 / 配置抽屉 / 状态栏 / API 中自由切换，工具链与缓存目录严格隔离。
- **完整板卡参数抽屉**：可视化配置 Flash 容量、分区表、PSRAM（QSP / OPI）、USB-CDC on Boot、CPU 频率等参数，实时生成标准 FQBN。
- **132 款预装教学与创客库**：覆盖传感器（32）、通信/网络（35）、显示/灯效（19）、电机/IO（28）、数据/工具（18），内置 `TFT_eSPI`、`U8g2`、`Adafruit GFX / SSD1306`、`FastLED`、`ArduinoJson`、`PubSubClient`、`ESPAsyncWebServer`、`ESP32 BLE` 等高频库，支持分类检索与一键 `#include`。
- **浏览器直连开发板**：内置 `esptool-js`（ESP32 全系 `.merged.bin`）与 AVR STK500v1（`.hex`）烧录器、**WebSerial DTR/RTS 硬件复位** 与内置串口监视器。
- **SSE 实时排队看板**：顶部状态胶囊与「实时排队进度」浮层基于 `GET /v1/queue/stream` 持久推送，亚秒级刷新三大架构池的排队数与编译槽位，带心跳保活、防抖重连和切回前台自动恢复。

### 2. 解耦控制面、安全沙箱与分级加速
- **崩溃可恢复任务状态机**：PostgreSQL 事务性 `job_dispatch_outbox` + Worker 租约围栏（`lease_token`）；Worker 异常退出后租约过期自动重入队，失租旧进程无法覆盖新状态。
- **多层隔离沙箱**：每次编译在独立 `tmpfs` 目录中通过 `bubblewrap` 禁网/只读挂载工具链，并由 `systemd-run --scope` 施加 `cgroup v2` 内存与 CPU 硬限；日志流限制在 256 KiB 内防止日志放大。
- **可审计 BoM v3 与防篡改交付**：每次构建绑定不可变 BoM v3 清单；固件上传、缓存读取与下载全程流式校验 **SHA-256 与字节长度**，检测到对象截断或损坏时 fail-closed 并自动触发恢复键重建自愈。
- **可切换的多级编译加速**：
  - **默认等价加速**：预编译 `core.a` 与第三方库归档缓存、纯打包参数（`FlashSize` / `FlashFreq` / `PartitionScheme`）免重编纯 Go 镜像打包、确定性语法错误直返、Schema v2 动态 PCH 预热。
  - **实验性 Split-Link 分体链接**（源码默认关闭，按需启用）：离线预链接 `core` / `wifi` / `ble` 三档底座，在线通过 ELF / GNU `ar` 符号闭包路由器仅链接用户代码，不兼容或超预算时自动无缝回退标准完整链接，前端亦提供「标准链接模式」单次强制开关。

---

## 系统架构

```mermaid
flowchart LR
    U["Browser<br/>CK Arduino Studio Web IDE<br/>WebSerial / SSE"]
    API["Stateless API Server<br/>(cmd/api-server)<br/>Auth · RateLimit · SSE Hub"]
    PG[("PostgreSQL<br/>Jobs · Outbox · Cache Index")]
    NATS[("NATS JetStream<br/>avr · esp32_riscv · esp32_xtensa")]
    OBJ[("Immutable Object Store<br/>Local / S3 / MinIO / OSS")]
    W1["Worker Pool: AVR<br/>bwrap + cgroup v2 + tmpfs"]
    W2["Worker Pool: ESP32 RISC-V<br/>3.3.13 / 4.0.0 + bwrap + cgroup v2"]
    W3["Worker Pool: ESP32 Xtensa<br/>3.3.13 / 4.0.0 + bwrap + cgroup v2"]

    U -->|"REST / SSE / gzip FW"| API
    API <--> PG
    API -->|"Outbox Relay"| NATS
    API <-->|"SHA-256 Verified Stream"| OBJ
    NATS --> W1
    NATS --> W2
    NATS --> W3
    W1 <-->|"Lease Fence"| PG
    W2 <-->|"Lease Fence"| PG
    W3 <-->|"Lease Fence"| PG
    W1 -->|"Upload + BoM"| OBJ
    W2 -->|"Upload + BoM"| OBJ
    W3 -->|"Upload + BoM"| OBJ
```

### 默认启用能力 vs 实验性可选能力

为了避免“默认行为与实验优化混为一谈”，下表明确区分当前源码的默认策略与边界（详细原理见 [docs/ARCHITECTURE.md](./docs/ARCHITECTURE.md)）：

| 模块 | 源码默认状态 | 说明与边界 |
| --- | --- | --- |
| API / Worker 解耦 + PG 事务 Outbox + 租约围栏 | **默认开启** | API 不含本地编译器；Worker 崩溃后租约到期自动重入队 |
| BoM v3 密码学清单 + 流式 SHA-256 验签与损坏自愈 | **默认开启** | 缓存/下载发现截断或篡改时 fail-closed，损坏缓存自动用恢复键自愈 |
| `bubblewrap` + `cgroup v2` + `tmpfs` 编译沙箱 | **默认开启** | 强制禁网、只读挂载 SDK、内存/CPU/日志硬上限 |
| 身份隔离、作用域幂等、令牌桶限流与原子并发硬上限 | **默认开启** | 详见 [安全、权限与限流边界](#安全权限与限流边界) |
| 内嵌 Web IDE + WebSerial 烧录/复位 + SSE 实时队列看板 | **默认开启** | `/v1/queue/stream` 共享单轮询广播，0 订阅时 0 DB 查询 |
| 预编译核心/库缓存 + 纯打包参数免重编 + 动态 PCH | **默认开启** | 仅 `FlashSize`/`FlashFreq`/`PartitionScheme` 复用 `.o`；遇未知宏或自定义配置头文件时 fail-closed |
| **ESP32 双内核热切换（`3.3.13` / `4.0.0`）** | **按需配置** (`ACBE_ESP32_CORES` / `ACBE_ESP32_CORE_DIRS`) | 两套独立工具链目录零污染共存，共享只读绑定 `user/libraries` |
| **ESP32 Split-Link 分体链接** | **默认关闭** (`ACBE_SPLIT_LINK_MODE=off`) | 实验性加速路径，改变链接与启动布局；`esptool image-info` 通过不等于全外设真机等价，需按板型灰度验证并支持 `standard_link: true` 一键回退 |
| **跨编译选项启发式库继承** | **默认关闭** (`ACBE_HEURISTIC_LIB_INHERIT=false`) | 避免手工符号扫描规则漂移；默认按编译选项哈希严格隔离缓存 |

---

## 支持的开发板（9 款）

| Base FQBN | 架构池 (`ArchPool`) | Core 版本 | 固件产物 | 浏览器烧录协议 |
| --- | --- | --- | --- | --- |
| `arduino:avr:uno` | `avr`（高优先） | `arduino:avr@1.8.8` | `firmware.hex` | WebSerial STK500v1 |
| `arduino:avr:nano` | `avr`（高优先） | `arduino:avr@1.8.8` | `firmware.hex` | WebSerial STK500v1 |
| `arduino:avr:mega` | `avr`（高优先） | `arduino:avr@1.8.8` | `firmware.hex` | WebSerial STK500v1 |
| `esp32:esp32:esp32c3` | `esp32_riscv`（中优先） | `esp32@3.3.13`（默认） / `4.0.0` | `firmware.merged.bin` (`0x0`) | WebSerial `esptool-js` |
| `esp32:esp32:esp32c5` | `esp32_riscv`（中优先） | `esp32@3.3.13`（默认） / `4.0.0` | `firmware.merged.bin` (`0x0`) | WebSerial `esptool-js` |
| `esp32:esp32:esp32c6` | `esp32_riscv`（中优先） | `esp32@3.3.13`（默认） / `4.0.0` | `firmware.merged.bin` (`0x0`) | WebSerial `esptool-js` |
| `esp32:esp32:esp32` | `esp32_xtensa`（标准） | `esp32@3.3.13`（默认） / `4.0.0` | `firmware.merged.bin` (`0x0`) | WebSerial `esptool-js` |
| `esp32:esp32:esp32s2` | `esp32_xtensa`（标准） | `esp32@3.3.13`（默认） / `4.0.0` | `firmware.merged.bin` (`0x0`) | WebSerial `esptool-js` |
| `esp32:esp32:esp32s3` | `esp32_xtensa`（标准） | `esp32@3.3.13`（默认） / `4.0.0` | `firmware.merged.bin` (`0x0`) | WebSerial `esptool-js` |

> 多池共享单机部署时，调度器按 `avr > esp32_riscv > esp32_xtensa` 分配槽位，等待超过 15 秒自动防饥饿提权。

---

## 实测性能（4C4G 单机）

阅读任何构建耗时数据时，请明确区分 **三层缓存口径**（详见 [docs/BENCHMARKS.md](./docs/BENCHMARKS.md)）：
1. **产物缓存（Artifact Cache）**：相同源码、板参、内核与库组合直接秒出已验签固件；`no_cache: true` 仅关闭此层。
2. **预编译核心 / 库 / PCH / 底座**：离线或首次预热的 `core.a`、库 `.a`、`.h.gch` 与（启用 Split-Link 时的）预链接底座；`no_cache: true` 下仍会复用。
3. **全新冷编译**：无任何预编译底座、库和 PCH 的裸机首次构建。

### 百人同时提交实测摘要（单台 4 核 4 GiB 主机 · `max_compiles=4` · `no_cache=true`）

测试链路：100 个并发客户端同毫秒发起 `POST /v1/jobs`（每份源码不同、产出 100 份不同 SHA-256 固件）→ 订阅 SSE → 下载固件并逐一校验 SHA-256。

| 100 并发场景（4C4G · 4 并行槽位） | 成功率 | 总耗时 / 吞吐 | 纯编译 P50 / P95 | 端到端等待+编译 P50 / P95 | 峰值内存 |
| --- | --- | ---: | ---: | ---: | ---: |
| 100 人 AVR 多库（标准链接） | `100 / 100` | `20.98 s` (`4.77/s`) | `0.69 s` / `1.06 s` | `11.08 s` / `20.11 s` | `≤1.25 GiB` |
| 100 人课堂混合（50 AVR + 30 C3 + 10 ESP32 + 10 S3，开启 Split-Link） | `100 / 100` | `53.94 s` (`1.85/s`) | `1.07 s` / `7.04 s` | `24.49 s` / `52.64 s` | `1.66 GiB` |
| 100 人全 9 板双内核重型混合（含 BLE / WiFi / OLED / JSON / Async） | `98 / 100`* | `184.53 s` (`0.53/s`) | `3.82 s` / `14.59 s` | `99.41 s` / `174.38 s` | `1.91 GiB` |
| 100 人重型屏幕 + WiFi + JSON（标准全量链接对比） | `100 / 100` | `105.38 s` (`0.95/s`) | `4.04 s` / `6.97 s` | `64.51 s` / `100.75 s` | `1.37 GiB` |
| 100 人同模板课堂齐射（开启产物缓存 + `?wait_ms=500`） | `100 / 100` | `5.85 s` (`17.10/s`) | 缓存命中 | 全部 `< 6 s` | 可用 `≥3.0 GiB` |

> \* 注：第 3 组中 2 例失败为上游 `FastLED@3.7.8` 源码尚未适配 `ESP32-C5` 的主动 `#error`；其余 98 份全部编过（其中 73/73 可用 Split-Link 的任务全部命中，0 次回退 `arduino-cli`）。
>
> **客观边界**：上述数据验证了 **4C4G 单机可以接住 100 人并发突发并稳定消化完（0 OOM）**；但并发槽位固定为 4 时，后排用户的大部分时间花在排队上，并非“百人同时点编译每个人都能几秒出包”。要缩短高峰端到端等待，可通过共享 PostgreSQL / NATS / S3 横向增加 Worker 节点。

---

## 安全、权限与限流边界

| 防护机制 | 默认策略 | 关键环境变量 |
| --- | --- | --- |
| **浏览器课堂免登录隔离** | 默认 `ACBE_REQUIRE_AUTH=false`；自动签发 `HttpOnly; SameSite=Lax`（HTTPS 下附带 `Secure`）HMAC-SHA256 会话 Cookie（服务端校验过期时间，不回显到响应头）；跨会话访问他人任务/SSE/固件/取消统一返回 `404` | `ACBE_SESSION_SECRET`（生产必设 32+ 字节随机串）、`ACBE_SESSION_TTL`（默认 `168h`） |
| **严格 API Key 模式** | `ACBE_REQUIRE_AUTH=true` 后，所有 `/v1/*` 与 `/metrics` 仅接受 `Authorization: Bearer` 或 `X-API-Key`（携带有效访客 Cookie 仍返回 `401`）；仅 `/healthz`、`/readyz`、静态资源与 CORS 预检公开 | `ACBE_REQUIRE_AUTH`、`ACBE_API_KEYS`（`tenant:secret,ops:secret:admin`） |
| **历史无主任务隔离** | 迁移前 `owner_id=""` 的记录默认 fail-closed，仅管理员 API Key 可见 | — |
| **作用域幂等 & 载荷冲突检查** | 按 `(owner_id, Idempotency-Key)` 去重并校验规范化 `request_hash`：同键同载荷返回已有任务，同键异载荷返回 `409 Conflict`；新幂等键同样走完整限流与队列检查 | 请求头 `Idempotency-Key` |
| **限流与原子硬上限** | 令牌桶限流（单会话默认 20 RPM / 突发 10；单 IP 默认 240 RPM / 突发 120，兼容教室 NAT）；单会话在途（默认 3）、单租户在途（默认 50）与全局队列深度（默认 500）通过 PG `pg_advisory_xact_lock` 与建任务原子校验，超限 `429`、存储故障 fail-closed `503` | `ACBE_RATE_LIMIT_OWNER_RPM`、`ACBE_RATE_LIMIT_IP_RPM`、`ACBE_MAX_ACTIVE_PER_OWNER`、`ACBE_MAX_ACTIVE_PER_TENANT`、`ACBE_MAX_QUEUE` |

---

## 快速开始

### 1. 运行测试与静态检查

```bash
go vet ./...
go test -count=1 ./...
go test -race -count=1 ./...
```

### 2. 本地 Docker Compose 开发联调（仅限开发测试）

[`deploy/docker-compose.yml`](./deploy/docker-compose.yml) 拉起 PostgreSQL、NATS JetStream、MinIO、API、Worker 与 Prometheus，所有端口仅绑定 `127.0.0.1` 且默认关闭 Split-Link：

```bash
cp deploy/.env.example deploy/.env
# 建议先替换 deploy/.env 中的本地密码与 ACBE_SESSION_SECRET
docker compose --env-file deploy/.env -f deploy/docker-compose.yml up --build
```

> **注意**：容器内嵌套运行 `bubblewrap` 需要放宽容器 `apparmor/seccomp`，因此 `docker-compose.yml` 仅用于本地联调，**勿直接作为公网生产模板**。

### 3. 单机 Linux 生产部署（`systemd` + Caddy HTTPS）

推荐使用 Ubuntu 22.04+（内核支持 unified `cgroup v2` 与 `bubblewrap`）：

1. 参考 [`deploy/scripts/install-single-node-4c4g.sh`](./deploy/scripts/install-single-node-4c4g.sh) 安装 PostgreSQL、NATS JetStream、`arduino-cli` 工具链、预编译底座与 `systemd` 服务。
2. 如需开启 **ESP32 双内核热切换**，在 `/etc/acbe/env` 中配置 `ACBE_ESP32_CORES=3.3.13,4.0.0` 与 `ACBE_ESP32_CORE_DIRS=3.3.13=/path/to/3.3.13,4.0.0=/path/to/4.0.0`。
3. 使用 [`deploy/caddy/acbe.caddy.example`](./deploy/caddy/acbe.caddy.example) 配置自动 HTTPS 反代，并确认 `/etc/acbe/env` 中已设置持久化的 `ACBE_SESSION_SECRET`。
4. 升级与回滚操作清单见 [`deploy/PHASE3B_ROLLBACK_AND_RUNBOOK.md`](./deploy/PHASE3B_ROLLBACK_AND_RUNBOOK.md)。

---

## HTTP & SSE API

| 路由 | 方法 | 说明 |
| --- | --- | --- |
| `/` | `GET` | 内嵌 CK Arduino Studio Web IDE |
| `/v1/boards` | `GET` | 支持板型白名单、ESP32 `core_versions`、配置菜单 Schema、预设与队列摘要 |
| `/v1/libraries` | `GET` | 预装第三方库清单（名称、版本、分类、主头文件与架构标签） |
| `/v1/queue/status` | `GET` | 轻量级实时队列与编译槽位 JSON 快照（`Cache-Control: no-store`） |
| `/v1/queue/stream` | `GET` | 全站队列状态 SSE 持久推送流（`queue_status` + `heartbeat`） |
| `/v1/jobs` | `POST` | 提交编译任务（支持 `code`/`files`、`fqbn`、`core_version`、`board_options`、`no_cache`、`standard_link`、`Idempotency-Key`、`?wait_ms=`） |
| `/v1/jobs/{id}` | `GET` | 查询任务详情与构建产物元数据（需归属匹配） |
| `/v1/jobs/{id}/events` | `GET` | 单任务构建日志与进度 SSE 流，支持 `Last-Event-ID` 断线重放（需归属匹配） |
| `/v1/jobs/{id}/firmware` | `GET` | 流式 SHA-256 验签后下载固件，支持 `gzip`（需归属匹配） |
| `/v1/jobs/{id}/cancel` | `POST` | 取消非终态任务（需归属匹配） |
| `/v1/bom/{digest}` | `GET` | 查询并现场密码学重算验签 BoM v3 清单 |
| `/healthz`, `/readyz`, `/metrics` | `GET` | 存活探针、依赖就绪探针与 Prometheus 指标 |

<details>
<summary>示例：通过 curl 提交一次 ESP32 3.3.13 编译任务并下载验签固件</summary>

```bash
# 1. 提交编译任务（wait_ms=15000 尝试同步等待快速完成，超时则返回 202）
curl -sS -c cookies.txt -X POST "https://goodicc.shop/v1/jobs?wait_ms=15000" \
  -H "Content-Type: application/json" \
  -d '{
    "fqbn": "esp32:esp32:esp32",
    "core_version": "3.3.13",
    "code": "void setup(){ Serial.begin(115200); }\nvoid loop(){ delay(1000); }\n"
  }'

# 2. 使用同一会话 Cookie（或 API Key）下载 SHA-256 验签后的合并固件
curl -sS -b cookies.txt -D - "https://goodicc.shop/v1/jobs/<job_id>/firmware" -o firmware.merged.bin
```

</details>

---

## 仓库结构

```text
.
├── cmd/
│   ├── api-server/        # 无状态控制面 HTTP / SSE / Web IDE 服务
│   ├── worker-agent/      # 隔离编译 Worker（支持单池与共享门控多池）
│   ├── acbe-gc/           # 过期任务与对象存储 Mark-and-Sweep 垃圾回收
│   ├── loadtest/          # 并发编译与 SHA-256 唯一性压测工具
│   └── a1-verify/         # 离线/在线构建验收工具
├── internal/
│   ├── api/               # REST / SSE 路由、会话与 API Key 鉴权、限流、队列广播中心
│   ├── boards/            # 9 款板型白名单、双内核目录路由与配置 Schema
│   ├── bom/               # BoM v3 清单采集、签名与读取验签
│   ├── compiler/          # 编译内核、纯 Go elf2image/打包、动态 PCH 与可选 Split-Link
│   ├── jobs/              # PostgreSQL/内存状态机、事务 Outbox、租约围栏与原子准入
│   ├── queue/             # NATS JetStream 按架构池拉取消费封装
│   ├── sandbox/           # bubblewrap + systemd-run cgroup v2 + 有界日志沙箱
│   ├── storage/           # 不可变对象存储（Local / S3 / MinIO / OSS）与流式验签
│   ├── web/               # embed.FS 内嵌 CK Arduino Studio Web IDE 与 WebSerial 烧录器
│   └── worker/            # 优先级防饥饿调度器与缓存损坏自愈逻辑
├── deploy/                # systemd、Caddy、Docker Compose、预热与部署脚本、回滚手册
├── docs/                  # 架构边界说明与完整压测记录
└── phase2-baseline/       # Phase-2 只读冻结基线（请勿修改）
```

---

## 开源协议

本项目基于 [MIT License](./LICENSE) 开源。欢迎通过 Issue 与 Pull Request 反馈问题、补充硬件实机验证报告或扩展板卡/库支持。
