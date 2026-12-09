# Architecture & Compatibility Boundaries

本文档记录 CK Arduino Studio（Arduino Cloud Build Engine）的模块结构、核心机制，以及实验性加速路径的已知边界与演进方向。

## 1. 仓库模块总览

- [`phase2-baseline/`](../phase2-baseline/) — Phase-2 只读冻结基线（黄金固件基准与原始压测配置）。
- [`internal/boards/`](../internal/boards/) — 9 款板型白名单、ESP32/AVR 配置菜单 Schema、文件名与路径穿越校验。
- [`internal/sandbox/`](../internal/sandbox/) — `bubblewrap` 命名空间隔离、`systemd-run --scope` cgroup v2 资源硬限、256 KiB 有界日志流。
- [`internal/compiler/`](../internal/compiler/) — 无状态编译内核、多文件预处理、`arduino-ctags` 原型生成、纯 Go ESP32 `elf2image` + 分区表/合并镜像打包、库/PCH 缓存以及可选的 Split-Link 执行器。
- [`internal/bom/`](../internal/bom/) — Schema v3 环境与单次构建清单采集、不可变存储与读取重算验签。
- [`internal/storage/`](../internal/storage/) — 不可变对象存储接口（本地 `LocalStore` + S3/OSS/MinIO SigV4 适配器），支持流式 SHA-256 与长度校验、并发幂等及损坏自愈恢复键。
- [`internal/jobs/`](../internal/jobs/) — PostgreSQL（`pgx/v5`）与内存状态机、事务性 `job_dispatch_outbox`、`lease_token` 围栏、崩溃租约恢复与归属/作用域幂等约束。
- [`internal/queue/`](../internal/queue/) — 按架构池隔离的 NATS JetStream 拉取消费与内存测试 Broker。
- [`internal/api/`](../internal/api/) — 无状态控制面 REST/SSE/固件/BoM/Prometheus 服务，含签名会话 Cookie、API Key 鉴权、归属隔离、令牌桶限流与队列背压。
- [`internal/worker/`](../internal/worker/) — 独立编译 Worker，支持单池或多池共享防饥饿优先级门控（`avr > esp32_riscv > esp32_xtensa`，超时自动提权）。
- [`internal/web/`](../internal/web/) — `embed.FS` 内嵌 Web IDE、WebSerial 烧录器（`esptool-js` + AVR STK500v1）、硬件复位与串口监视器。
- [`cmd/acbe-gc/`](../cmd/acbe-gc/) — 过期任务与对象存储 Mark-and-Sweep 垃圾回收器（搭配 `acbe-gc.timer`）。

## 2. 编译加速分层与兼容性边界

### 第一层：与官方工具链语义等价的优化（默认开启）
1. **预编译 `core.a` 与板载/第三方库缓存**：在相同芯片、SDK 与编译选项下复用预编译归档 `.a` / `.o`。
2. **纯打包参数分离**（`FlashSize`、`FlashFreq`、`PartitionScheme`）：不改变 C/C++ 编译期代码生成，仅使用纯 Go 镜像工具重新生成 `bootloader.bin`、`partitions.bin` 与 `.merged.bin`。
3. **沙箱内确定性报错直返**：明确的用户源码编译错误不重复回退调用 `arduino-cli`。

### 第二层：实验性 Split-Link 分体链接（默认关闭：`ACBE_SPLIT_LINK_MODE=off`）
- **工作原理**：离线预链接基础运行时底座（`split/core` 与 `split/wifi`），在线构建时用 `ld --just-symbols` 仅链接用户目标文件与增量库，再将用户段追加到 DROM/IROM/IRAM 中。
- **已知边界与约束**：
  1. 用户静态数据区受底座预留区上限约束（当前 `32 KiB` 用户静态 RAM、`8 KiB` 用户 IRAM）；超出或使用不支持段（如 `RTC_DATA_ATTR`）时自动回退标准全量链接。
  2. 用户 `.data` 搬运与 C++ `.init_array` 全局构造通过底座 `__attribute__((constructor(65535)))` 在 `app_main()` / `initArduino()` 之前执行（并在 `setup()` 保留幂等守卫），但仍属于自定义链接布局，不等同于官方工具链逐字节产物。
  3. **`esptool image-info` 验签仅证明镜像结构与校验和合法，不等于真机运行时行为等价**。因此源码默认将 `ACBE_SPLIT_LINK_MODE` 设为 `off`，支持通过 `allowlist` 按板型灰度开放，并在 API（`standard_link: true`）与 Web IDE 配置面板提供单次构建强制回退标准完整链接的开关。
- **运行态验证规划**：
  - 自动化仿真验证：使用 Espressif QEMU（`qemu-system-xtensa` / `qemu-system-riscv32`）引导并比对 Split-Link 与标准构建的串口输出（全局构造顺序、`.data/.bss`、STL、中断与定时）。
  - 实体板回归清单：对开放到 `allowlist` 的每款板型逐项实机验证 WiFi/HTTP、I2C/SPI OLED、GPIO 中断、NeoPixel RMT 与深度睡眠，并在升级 ESP32 Core 版本时重新验证。

### 第三层：受控的启发式规则边界
- 跨编译选项的符号扫描库继承（`internal/compiler/compat_accel.go`）默认关闭（`ACBE_HEURISTIC_LIB_INHERIT=false`），以控制随着 Arduino/ESP32 生态升级带来的手工规则维护成本；对于 `CDCOnBoot=cdc`、`PSRAM=opi` 等高频编译级配置，推荐通过独立选项哈希缓存或离线预热预设解决。
- 任意未识别宏组合、前置本地配置头文件或库覆盖文件（如 `TFT_eSPI` 自定义 `User_Setup.h`）均按 fail-closed 原则跳过共享 PCH/缓存，必要时透明回退官方 `arduino-cli`。
