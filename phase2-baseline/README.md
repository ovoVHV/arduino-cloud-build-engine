# Arduino Cloud Build Engine — Phase-2 Frozen Baseline

本目录为 **Arduino Cloud Build Engine** 在 **Phase-2** 阶段冻结的真实运行基线源码、构建配置、优化脚本与验证报告集合，供评审审阅及 **Phase-3A**（分布式控制面 + BoM v3 + NATS JetStream + PostgreSQL + 分架构 Worker 池 + S3/OSS 对象存储）改造直接复用。

> **说明**：当前 Phase-2 仅在裸机 Ubuntu 22.04 上直接部署运行，尚未容器化（Docker 瘦身镜像将在 Phase-3A 按 AVR / ESP32 Xtensa / ESP32 RISC-V 拆分构建）。本包已清除全部服务器凭据、IP 与临时日志，不含任何敏感信息。

---

## 目录结构

```text
arduino-cloud-build-engine-phase2-baseline/
├── go.mod                                      # Go 1.21 模块定义（零外部依赖）
├── cmd/
│   ├── cloud-compiler/main.go                  # Go 云编译服务端 v2（API + 队列 + bwrap 执行 + BoM v2 BuildHash）
│   └── loadtest/main.go                        # 高并发压测与 SHA-256 固件校验客户端 v2
├── configs/
│   ├── arduino-cli/
│   │   ├── arduino-cli-install.yaml            # 离线安装与核心预热配置
│   │   └── cli-sandbox.yaml                    # bwrap 沙箱内只读数据目录配置参考
│   └── esp32-4.0.0/
│       ├── platform.local.txt                  # 核心优化配置（-g0 顺序、-Wl,-S、ld_flags_nocref、缓存 bootloader、无填充 merge-bin）
│       ├── flags/
│       │   ├── esp32_ld_flags_nocref           # 去除 -Wl,--cref 后的 ESP32 链接参数
│       │   ├── esp32s3_ld_flags_nocref         # 去除 -Wl,--cref 后的 ESP32-S3 链接参数
│       │   └── esp32c3_ld_flags_nocref         # 去除 -Wl,--cref 后的 ESP32-C3 链接参数
│       └── libraries/
│           ├── WiFi/library.properties         # precompiled=full 配置
│           ├── Network/library.properties      # precompiled=full 配置
│           ├── HTTPClient/library.properties   # precompiled=full 配置
│           └── NetworkClientSecure/library.properties
├── scripts/
│   ├── setup-phase2-env.sh                     # 从零复现 Phase-2 优化环境的一键脚本（Ubuntu 22.04/24.04）
│   ├── cached-bootloader.sh                    # platform.local.txt 调用的预缓存 Bootloader 钩子脚本
│   ├── start-worker-server.sh                  # Go 服务端启动脚本（含 ulimit 与 tmpfs 路径）
│   ├── verify-aba-cache.py                     # A -> B -> C(BoardOption) -> D(MultiFile .h) -> A 缓存字节级验证脚本
│   └── run_p0_esp32.sh                         # P0-2（25 份独立 ESP32-C3 + 100 份独立 ESP32 Classic 零缓存压测）实跑脚本
├── baseline/
│   └── ENVIRONMENT_INVENTORY.txt               # 实机冻结基线工具版本、core.a/静态库/PCH SHA-256 清单与 SDK 瘦身体积
└── docs/
    ├── arduino_cloud_compile_architecture.md   # Phase-1 千人并发总体架构研究报告
    ├── esp32_live_benchmark_report.md          # Phase-1 实机优化与千人请求压测报告
    └── phase2_validation_report.md             # Phase-2 瓶颈攻关、BoM 校验、四芯片与零缓存独立代码压测报告
```

---

## 快速编译与运行（Linux x86_64）

```bash
# 1. 交叉编译服务端与压测工具（支持在 Windows/macOS/Linux 构建静态二进制）
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o bin/cloud-compiler-linux ./cmd/cloud-compiler
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o bin/loadtest-linux ./cmd/loadtest

# 2. 在目标 Ubuntu 22.04/24.04 服务器上复现 Phase-2 优化环境
sudo bash scripts/setup-phase2-env.sh
sudo cp bin/cloud-compiler-linux bin/loadtest-linux /opt/arduino-cloud-bench/bin/

# 3. 启动编译服务（默认监听 127.0.0.1:18080，每槽位 -j 1 + bwrap 沙箱 + tmpfs）
WORKERS=4 JOBS=1 CACHE=true SANDBOX=true bash scripts/start-worker-server.sh

# 4. 运行缓存正确性验证
python3 scripts/verify-aba-cache.py http://127.0.0.1:18080
```

---

## 移交 Phase-3A 改造的关键边界说明

建议**原样保留 Phase-2 已验证的编译内核优化**（`platform.local.txt`、`ld_flags_nocref`、SDK `.a` `--strip-debug`、`precompiled=full`、`core.a` `extra_paths`、`Arduino.h.gch`、`cached-bootloader.sh`、`bwrap` + `tmpfs` + `-j 1`），并重点重构以下 5 块单机原型局限：

1. **BoM v2 → BoM v3（A1）**：当前 `cmd/cloud-compiler/main.go` 中的 `computeEnvDigest()` 尚未逐文件覆盖三方库 `.h/.hpp/.c/.cpp` 源文件、`variants/`、`.ld` 链接脚本、`.gch` 文件及编译器/`esptool` 二进制，也未持久化可审计的 `bom_manifest.json`（`GET /v1/bom/{digest}`）。
2. **进程内 channel 队列 → PostgreSQL + NATS JetStream（A2/A4）**：当前 `Server.queue` 与 `Server.inflight` 位于单进程内存，需拆分为无状态 Control Plane API + PostgreSQL 权威状态表 + JetStream 持久化队列，补齐 Lease、Fencing Token、心跳超时重投与幂等提交。
3. **单体服务 → 分架构 Worker 池（A3）**：拆分独立 Worker 镜像与队列主题：`avr`、`esp32_xtensa`（ESP32 / ESP32-S3）、`esp32_riscv`（ESP32-C3），并补齐 `cgroup v2`（`MemoryMax`/`CPUQuota`/`TasksMax`）硬隔离。
4. **本地磁盘产物 → 对象存储适配层（A5）**：当前 `handleArtifact()` 使用本地 `/opt/arduino-cloud-bench/artifacts` 配合 `http.ServeFile`，需替换为 S3 / OSS / COS / R2 适配层 + CDN HTTPS 预签名直下与 `Range` 断点续传。
5. **可观测性（A6）**：将 `/v1/metrics` JSON 升级为标准 Prometheus `/metrics` 指标（Compile/Queue/E2E Histogram、Worker 槽位、故障恢复计数等）。
