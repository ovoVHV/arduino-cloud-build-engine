# 架构说明与已知边界

这份文档记录 CK Arduino Studio 内部各个模块怎么配合工作，以及几个编译加速手段的设计边界。

## 1. 模块划分

- [`phase2-baseline/`](../phase2-baseline/) — 早期 Phase-2 只读归档，保留当时的基线代码和脚本。
- [`internal/boards/`](../internal/boards/) — 9 款开发板白名单、ESP32 双内核（`3.3.13` / `4.0.0`）路径解析、配置菜单定义与文件名校验。
- [`internal/sandbox/`](../internal/sandbox/) — `bubblewrap` 隔离（断网 + 只读挂载工具链）、`systemd-run --scope` 的 cgroup v2 内存/CPU 限制、256 KiB 日志截断。
- [`internal/compiler/`](../internal/compiler/) — 核心编译流程、多文件处理、`arduino-ctags` 原型生成、纯 Go 实现的 ESP32 `elf2image` / 分区表 / 合并镜像打包、动态 PCH 缓存、第三方库缓存，以及可选的 Split-Link。
- [`internal/bom/`](../internal/bom/) — 记录每次构建用的工具链和库版本摘要，读取时重新核对哈希。
- [`internal/storage/`](../internal/storage/) — 本地目录与 S3 / MinIO / OSS 存储封装，读写都做流式 SHA-256 与长度检查；发现缓存文件损坏时改用新 key 重新写入修复。
- [`internal/jobs/`](../internal/jobs/) — PostgreSQL（`pgx/v5`）和内存版的任务状态机：用事务 outbox 保证入队不丢消息，用 `lease_token` 防止失租的旧 Worker 覆盖状态，用 `pg_advisory_xact_lock` 在建任务时原子校验并发上限。
- [`internal/queue/`](../internal/queue/) — 按 `avr`、`esp32_riscv`、`esp32_xtensa` 拆分的 NATS JetStream 队列。
- [`internal/api/`](../internal/api/) — HTTP / SSE 服务、Cookie 与 API Key 鉴权、限流，以及全站队列状态广播（`/v1/queue/stream`）。
- [`internal/worker/`](../internal/worker/) — 编译 Worker；单机多池共用时按 `avr > esp32_riscv > esp32_xtensa` 分配槽位，排队超过 15 秒的任务自动提权，避免大项目把小板子堵死或者反过来饿死。
- [`internal/web/`](../internal/web/) — 通过 `embed.FS` 打进二进制的网页 IDE、WebSerial 烧录（`esptool-js` + AVR STK500v1）、硬件复位和串口监视器。
- [`cmd/acbe-gc/`](../cmd/acbe-gc/) — 清理过期任务记录和孤儿固件文件（配合 `acbe-gc.timer` 定时跑）。

## 2. 实时状态推送（SSE）

1. **单任务日志流（`GET /v1/jobs/{id}/events`）**：按会话或租户隔离，支持 `Last-Event-ID` 断线重放。缓存自愈事件和任务成功状态在同一个数据库事务里提交，避免前端收到异常事件但任务其实失败了。
2. **全站队列流（`GET /v1/queue/stream` 与 `GET /v1/queue/status`）**：
   - 服务端用一个共享的 `queueStreamHub` 扇出给所有打开网页的浏览器。没人打开网页时不查库；有人连着时每 `400ms` 查一次计数，提交或取消任务时会立刻唤醒推送，数字没变就不发空消息。
   - 定时发 `heartbeat` 刷新页面时间戳，也能避免被代理当空闲连接掐断；如果查库短暂失败，不往前端发假的 0（`/v1/queue/status` 直接返 `503`）。
   - 服务关闭时主动断开 SSE 订阅，重启不会卡住。

## 3. ESP32 双内核共存

配置 `ACBE_ESP32_CORES=3.3.13,4.0.0` 和 `ACBE_ESP32_CORE_DIRS` 后，两套工具链放在各自独立的目录里：
- **`3.3.13`（ESP-IDF 5.5，默认）**：保留老的 `BLEDevice.h` / `BLEServer.h` / `BLE2902.h` 和 `FastLED` 等生态库兼容性。
- **`4.0.0`（ESP-IDF 6）**：提供新版 `BLE.h` 和 Matter 支持。
- 两边只共享只读的 `user/libraries`（132 个第三方库），`core.a`、编译好的库 `.a`、PCH、Split-Link 底座、构建清单和固件缓存全部按内核版本隔离。

## 4. 编译加速与兼容边界

### 默认开启（和官方工具链等价）
1. **预编译 `core.a` 和第三方库缓存**：芯片、内核和编译选项完全一致时直接复用 `.a` / `.o`。
2. **纯打包参数分离**：只改 `FlashSize`、`FlashFreq`、`PartitionScheme` 时不需要重新跑编译器，直接用 Go 重新打包 `bootloader.bin`、`partitions.bin` 和 `.merged.bin`。
3. **动态 PCH（Schema v2）**：只有当本次代码引入的头文件是某个预热 PCH 头文件的严格子集、且宏和选项一致时才命中；热点但还没预热的组合丢进后台有界队列慢慢编译，不阻塞当前请求。
4. **明确语法错误直接返回**：用户代码写错导致编译失败时直接把报错返回，不再白白重跑一次 `arduino-cli`。

### 实验性：ESP32 Split-Link（默认关闭：`ACBE_SPLIT_LINK_MODE=off`）
- **做法**：提前把每个板型 × 内核的基础运行时链接成三档底座（`split/core`、`split/wifi`、`split/ble`，均保留完整 `libpthread.a`），在线编译时分析用户代码和第三方库的 ELF 符号，选能满足依赖的最小底座，用 `ld --just-symbols` 只链增量部分再拼成镜像。
- **要注意的限制**：
  1. 底座给用户代码预留的静态内存空间有限（目前 `32 KiB` 静态 RAM、`8 KiB` IRAM），超出或者用到不支持的段（比如 `RTC_DATA_ATTR`）以及底座里没有的符号时，会自动退回标准全量链接。
  2. 用户 `.data` 复制和 C++ 全局构造函数是通过底座里的 constructor 钩子手动触发的，启动时序和官方完整链接不完全一致。
  3. **`esptool image-info` 校验通过只说明镜像格式没坏，不代表所有外设在真机上表现都和标准编译 100% 一样**。所以源码默认把它关掉，建议只对自己实机测过的板型用 `allowlist` 开启；前端和 API 也都留了 `standard_link` 开关可以随时切回标准链接。
- **后续验证计划**：
  - 接入 Espressif QEMU 跑启动、全局构造、中断和定时器的串口比对测试；
  - 对放开到 `allowlist` 的板型做实体板回归（WiFi/HTTP、BLE、I2C/SPI 屏幕、GPIO 中断、NeoPixel、深度睡眠）。

### 启发式跨选项库继承（默认关闭：`ACBE_HEURISTIC_LIB_INHERIT=false`）
- 靠扫源码猜某个库受不受编译选项影响，随着生态升级维护成本会越来越高，所以默认关闭。常用的 `CDCOnBoot=cdc`、`PSRAM=opi` 等组合直接按选项哈希独立缓存。
- 遇到自定义前置配置头文件（比如 `TFT_eSPI` 自己的 `User_Setup.h`）或无法确认的宏时，直接跳过共享缓存，必要时自动退回官方 `arduino-cli`。
