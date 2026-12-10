# CK Arduino Studio (Arduino Cloud Build Engine)

面向 **Arduino C/C++** 教学与嵌入式开发的开源云端 IDE 及分布式固件构建引擎。支持 **3 款 AVR + 6 款 ESP32 共 9 块开发板**，内嵌零外部 CDN 依赖的 Web IDE、**WebSerial 一键烧录 / 硬件复位 / 串口监视器**，以及基于 PostgreSQL、NATS JetStream、对象存储、`bubblewrap` 与 `cgroup v2` 的解耦编译控制面与 Worker 架构。

- **开源协议**：[MIT License](./LICENSE)
- **源码仓库**：<https://github.com/ovoVHV/arduino-cloud-build-engine>
- **详细架构与里程碑**：[docs/ARCHITECTURE.md](./docs/ARCHITECTURE.md)
- **完整基准与压测记录**：[docs/BENCHMARKS.md](./docs/BENCHMARKS.md)

> **分支与冻结基线说明**：[`phase2-baseline/`](./phase2-baseline/) 为 Phase-2 只读冻结基线。当前最新代码位于 `feat/phase3a` 分支。

---

## 默认启用能力 vs 实验性可选能力

| 模块 | 默认状态 | 说明与边界 |
| --- | --- | --- |
| 控制面 API / Worker 解耦 + PG 事务 Outbox + 租约围栏 | **默认开启** | API 无本地编译器；Worker 崩溃后租约过期自动重入队 |
| BoM v3 环境清单审计 + 对象存储流式 SHA-256 验签 | **默认开启** | 读取或下载发现截断/篡改时 fail-closed 并触发缓存失效 |
| `bubblewrap` + `cgroup v2` + `tmpfs` 编译沙箱 | **默认开启** | 限制网络、文件系统、内存与 CPU；单机与容器均有约束 |
| 身份隔离、作用域幂等、限流与队列背压 | **默认开启** | 详见下方「安全、权限与限流边界」 |
| 预编译核心库 + 第三方库缓存 + 纯打包参数免重编 | **默认开启** | 仅 `FlashSize`/`FlashFreq`/`PartitionScheme` 复用已编译 `.o` |
| **ESP32 双内核热切换 (`3.3.13` / `4.0.0`)** | **按需配置** (`ACBE_ESP32_CORES` / `ACBE_ESP32_CORE_DIRS`) | 两套独立工具链目录零污染共存，共享只读绑定 `user/libraries`；BoM v3 清单与产物缓存完全隔离 |
| 内嵌 Web IDE + WebSerial 烧录 / 硬件复位 / 串口监视器 | **默认开启** | 支持 ESP32 全系 `.merged.bin` 与 AVR `.hex` |
| **ESP32 Split-Link 分体链接** | **默认关闭** (`ACBE_SPLIT_LINK_MODE=off`) | 实验性加速路径，改变链接与启动布局；仅在验证范围内按需开启，支持按任务 `standard_link: true` 强制标准链接 |
| **跨编译参数启发式库继承** | **默认关闭** (`ACBE_HEURISTIC_LIB_INHERIT=false`) | 改用按编译选项哈希隔离的独立缓存，降低手工符号扫描规则维护风险 |

---

## 支持的开发板（9 款）

| Base FQBN | 架构池 (`ArchPool`) | Core 版本 | 固件产物 | 烧录方式 |
| --- | --- | --- | --- | --- |
| `arduino:avr:uno` | `avr` | `arduino:avr@1.8.8` | `firmware.hex` | WebSerial STK500v1 |
| `arduino:avr:nano` | `avr` | `arduino:avr@1.8.8` | `firmware.hex` | WebSerial STK500v1 |
| `arduino:avr:mega` | `avr` | `arduino:avr@1.8.8` | `firmware.hex` | WebSerial STK500v1 |
| `esp32:esp32:esp32` | `esp32_xtensa` | `esp32:esp32@3.3.13` (默认) / `4.0.0` (热切) | `firmware.merged.bin` (`0x0`) | WebSerial `esptool-js` |
| `esp32:esp32:esp32s2` | `esp32_xtensa` | `esp32:esp32@3.3.13` (默认) / `4.0.0` (热切) | `firmware.merged.bin` (`0x0`) | WebSerial `esptool-js` |
| `esp32:esp32:esp32s3` | `esp32_xtensa` | `esp32:esp32@3.3.13` (默认) / `4.0.0` (热切) | `firmware.merged.bin` (`0x0`) | WebSerial `esptool-js` |
| `esp32:esp32:esp32c3` | `esp32_riscv` | `esp32:esp32@3.3.13` (默认) / `4.0.0` (热切) | `firmware.merged.bin` (`0x0`) | WebSerial `esptool-js` |
| `esp32:esp32:esp32c5` | `esp32_riscv` | `esp32:esp32@3.3.13` (默认) / `4.0.0` (热切) | `firmware.merged.bin` (`0x0`) | WebSerial `esptool-js` |
| `esp32:esp32:esp32c6` | `esp32_riscv` | `esp32:esp32@3.3.13` (默认) / `4.0.0` (热切) | `firmware.merged.bin` (`0x0`) | WebSerial `esptool-js` |

> **ESP32 双内核说明**：`esp32:esp32@3.3.13`（ESP-IDF 5.5）保留经典 `BLEDevice.h` / `BLEServer.h` / `BLEUtils.h` / `BLE2902.h` 及 `FastLED` 等生态库兼容性；`esp32:esp32@4.0.0`（ESP-IDF 6）提供新版 `BLE.h` 与 Matter 能力。用户可在 Web IDE 顶栏、板卡配置抽屉、状态栏或 `POST /v1/jobs` 的 `core_version` 字段一键热切换，缓存与 BoM 摘要严格按内核隔离。

---

## 安全、权限与限流边界

控制面默认强制执行归属隔离与队列保护，适合直接接入浏览器课堂或企业网关：

1. **身份与任务归属隔离**
   - **浏览器 Web IDE 模式（默认 `ACBE_REQUIRE_AUTH=false`）**：服务端自动签发 `HttpOnly; SameSite=Lax`（HTTPS 下附带 `Secure`）的 HMAC-SHA256 签名会话 Cookie（`acbe_sid`，含服务端校验的签名过期时间，默认 7 天，可通过 `ACBE_SESSION_TTL` 调整；**不**在响应头回显凭据）。学生零登录即可使用，不同会话之间不能查看、订阅 SSE、下载固件或取消彼此的任务（跨归属访问统一返回 `404`）。
   - **无主历史任务隔离**：迁移前遗留的空 `owner_id` 记录默认 fail-closed，仅管理员 API Key 可访问，普通访客与租户统一返回 `404`。
   - **多租户 / 严格鉴权模式**：通过 `ACBE_API_KEYS`（格式 `tenantA:secret1,ops:secret2:admin`）支持 `Authorization: Bearer <key>` 与 `X-API-Key`；设置 `ACBE_REQUIRE_AUTH=true` 后，所有 `/v1/*` API 与 `/metrics` 都要求有效 API Key，即使请求携带有效访客 Cookie 仍返回 `401`。`/healthz`、`/readyz`、网页静态资源与 CORS `OPTIONS` 预检保持公开；严格模式下 Web IDE 的 API 调用仍须提供 API Key。
   - **持久化签名密钥**：生产环境务必配置固定随机的 `ACBE_SESSION_SECRET`（至少 32 字节十六进制），避免重启或多 API 副本导致会话失效。
2. **作用域幂等与载荷冲突校验**
   - 幂等键按 `(owner_id, idempotency_key)` 隔离，同时校验规范化请求指纹 `request_hash`：同键同载荷返回已有任务（`deduplicated: true`），同键异载荷返回 **`409 Conflict`**。
   - **不可绕过队列背压**：带全新非空 `Idempotency-Key` 的提交同样必须经过限流、单会话在途配额与全局 `MaxQueueDepth` 检查。
3. **限流与原子硬上限配额**
   - 单会话/租户令牌桶限流：`ACBE_RATE_LIMIT_OWNER_RPM`（默认 `20` 次/分，突发 `10`）。
   - 单 IP 防刷上限：`ACBE_RATE_LIMIT_IP_RPM`（默认 `240` 次/分，突发 `120`，兼容单教室出口 NAT 共用 IP）。
   - **原子在途配额与队列硬上限**：单会话在途（`queued + running`）上限 `ACBE_MAX_ACTIVE_PER_OWNER`（默认 `3`）、API Key 租户上限 `ACBE_MAX_ACTIVE_PER_TENANT`（默认 `50`）与全局队列上限 `ACBE_MAX_QUEUE`（默认 `500`）在同一事务内受数据库事务级咨询锁（`pg_advisory_xact_lock`）保护并与建任务原子提交；超限返回 `429 Too Many Requests` + `Retry-After`，存储不可用时 fail-closed 返回 `503 Service Unavailable` + `Retry-After`。配置了任一硬上限时，仓储必须实现原子 `AdmissionStore`，否则 API 启动失败。
   - **有界限流状态**：owner/IP 令牌桶各最多保留 4096 个近期 key；容量耗尽时拒绝新的 key 并返回 `429`，清理 15 分钟未活跃的记录后恢复接入。

---

## 性能与排队说明（4C4G 单机实测摘要）

阅读压测数据时请明确区分三层不同缓存，避免误解：

- **产物缓存（Artifact Cache）**：相同源码与配置直接复用已构建固件；`no_cache: true` 仅关闭此层。
- **预编译底座 / 预编译库 / PCH**：提前预热好的 `core.a`、库 `.a` 与 `.h.gch`；`no_cache: true` 下仍会复用。
- **全冷编译**：无任何预编译核心、库与 PCH 资产的首次构建。

在单台 **4C4G** 主机（`max_compiles=4`）上同毫秒释放 **100 个不同模板变体请求**（`no_cache=true`，关闭产物缓存，使用预编译底座/库）的实测区间如下（详细条件、CPU steal 比例与局限见 [docs/BENCHMARKS.md](./docs/BENCHMARKS.md)）：

| 100 人同时提交场景（4C4G · 4 编译槽位） | 纯编译 P95 | 端到端等待+编译+下载 P95 | 结论 |
| --- | ---: | ---: | --- |
| 100 人 AVR 多库 | `1.06 s` | `20.11 s` | 全部成功，排队占主要等待时间 |
| 100 人 ESP32 Classic（开启实验性 Split-Link） | `2.26 s` | `43.60 s` | 全部成功，单槽快但 100 并发仍需排队 |
| 100 人重型屏幕 + WiFi + JSON 混合 | `6.97 s` | `100.75 s` | 全部成功，峰值内存 `1.37 GB` |
| 100 人全 9 板混合（含约 27.9% 宿主机 CPU steal） | `19.76 s` | `162.85 s` | 全部成功，端到端耗时受并发槽位与宿主机负载制约 |

上述数据说明 **4C4G 单机可以接住百人突发并稳定消化完（0 失败 / 0 OOM）**，但并不意味着百人同时点击后每个人几秒钟都能出包——实际端到端耗时由队列排位与并行编译槽位数共同决定。

---

## 快速开始

### 1. 运行单元测试与静态检查

```bash
go test -count=1 ./...
go test -race -count=1 ./...
go vet ./...
```

### 2. 本地开发多服务模拟（仅限开发测试，勿直接用于生产）

[`deploy/docker-compose.yml`](./deploy/docker-compose.yml) 将 PostgreSQL、NATS、MinIO、API 与 Prometheus 全部仅绑定在 `127.0.0.1`，默认关闭 Split-Link：

```bash
cp deploy/.env.example deploy/.env
# 建议修改 deploy/.env 中的本地密码与 ACBE_SESSION_SECRET
docker compose --env-file deploy/.env -f deploy/docker-compose.yml up --build
```

> 说明：Docker 内运行嵌套 `bubblewrap` 需要放开容器 `apparmor/seccomp`，因此 `docker-compose.yml` 仅作本地联调参考；生产主机建议使用宿主机原生 `systemd` 部署（[`deploy/scripts/install-single-node-4c4g.sh`](./deploy/scripts/install-single-node-4c4g.sh)）配合 [`deploy/caddy/acbe.caddy.example`](./deploy/caddy/acbe.caddy.example) 提供 HTTPS 反代。

### 3. 控制面核心 API

| 路由 | 说明 |
| --- | --- |
| `GET /` | 内嵌 CK Arduino Studio Web IDE |
| `GET /v1/boards` | 支持板型、ESP32 可选内核列表 (`core_versions`)、配置菜单 Schema、预设与实时队列水位 |
| `GET /v1/libraries` | 预装第三方库目录 |
| `POST /v1/jobs` | 提交编译任务（支持 `core_version`、`Idempotency-Key`、`no_cache`、`standard_link`、`?wait_ms=`） |
| `GET /v1/jobs/{id}` | 查询任务状态（需归属匹配） |
| `GET /v1/jobs/{id}/events` | SSE 实时事件流，支持 `Last-Event-ID` 断线重放（需归属匹配） |
| `GET /v1/jobs/{id}/firmware` | 流式 SHA-256 验签后下载固件，支持 `gzip`（需归属匹配） |
| `POST /v1/jobs/{id}/cancel` | 取消非终态任务（需归属匹配） |
| `GET /v1/bom/{digest}` | 查询并现场密码学重算验签 BoM v3 清单 |
| `GET /metrics`, `/healthz`, `/readyz` | Prometheus 指标与健康探针 |

---

## 开源协议

本项目基于 [MIT License](./LICENSE) 开源。
