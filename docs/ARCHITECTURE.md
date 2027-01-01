# 架构说明与已知边界

这份文档记录 CK Arduino Studio 内部各个模块怎么配合工作，以及几个编译加速手段的设计边界。

## 1. 模块划分

- [`phase2-baseline/`](../phase2-baseline/) — 早期 Phase-2 只读归档，保留当时的基线代码和脚本。
- [`internal/boards/`](../internal/boards/) — 27 个基础板型、内核路径、参数菜单和工程校验。默认基础组 9 个；开启 32U4、扩展型号、STM32 和扩展架构后分别增加 2、9、1 和 6 个。积木支持由独立的[引脚配置](../internal/web/static/blocks-boards.mjs)决定，不从架构名推测。
- [`internal/sandbox/`](../internal/sandbox/) — `bubblewrap` 隔离（断网 + 只读挂载工具链）、`systemd-run --scope` 的 cgroup v2 内存/CPU 限制、256 KiB 日志截断。
- [`internal/compiler/`](../internal/compiler/) — 核心编译流程、多文件处理、`arduino-ctags` 原型生成、纯 Go 实现的 ESP32 `elf2image` / 分区表 / 合并镜像打包、动态 PCH 缓存、第三方库缓存，以及可选的 Split-Link。
- [`internal/bom/`](../internal/bom/) — 记录每次构建用的工具链和库版本摘要，读取时重新核对哈希。
- [`internal/storage/`](../internal/storage/) — 本地目录与 S3 / MinIO / OSS 存储封装，读写都做流式 SHA-256 与长度检查；发现缓存文件损坏时改用新 key 重新写入修复。
- [`internal/jobs/`](../internal/jobs/) — PostgreSQL（`pgx/v5`）和内存版的任务状态机：用事务 outbox 保证入队不丢消息，用 `lease_token` 防止失租的旧 Worker 覆盖状态，用 `pg_advisory_xact_lock` 在建任务时原子校验并发上限。
- [`internal/queue/`](../internal/queue/) — 按 `avr`、`esp32_riscv`、`esp32_xtensa`、`stm32`、`extended` 拆分的 NATS JetStream 队列。最后一组包含 ESP8266、Pico 与 UNO R4。队列只负责投递，任务是否仍可领取由任务仓库决定。
- [`internal/api/`](../internal/api/) — HTTP / SSE 服务、Cookie 与 API Key 鉴权、限流，以及全站队列状态广播（`/v1/queue/stream`）。
- [`internal/worker/`](../internal/worker/) — 编译 Worker；进程内共享槽位，调度考虑任务所有者、预计成本和等待时间。等待过久的请求优先。详见[单机调度](SINGLE_NODE_OPERATIONS.md#调度与编译)。
- [`internal/web/`](../internal/web/) — 嵌入 API 的网页 IDE、本机项目存储、积木生成器和串口监视器。浏览器依据板型和设备能力选择 Web Serial、WebUSB、UF2 卷或下载。见[写入限制与目标检查](../internal/web/static/firmware.mjs)。
- [`internal/analytics/`](../internal/analytics/) 和 [`internal/ops/`](../internal/ops/) — 构建统计和运行状态。运维面板与公开编译接口分开部署和授权。
- [`cmd/acbe-gc/`](../cmd/acbe-gc/) — 清理过期任务记录和孤儿固件文件（配合 `acbe-gc.timer` 定时跑）。

## 2. 实时状态推送（SSE）

领取前 Worker 先查任务元数据。不具备对应板型和内核时延迟退回队列，不消耗编译次数。仍须保证每个对外开放的板型和版本至少有一个在线 Worker；共享队列不保证一次就投递到合适的节点。

PostgreSQL 以数据库时间判断租约。续租、完成、失败、日志和编译进度均须持有有效租约，日志额外记录尝试次数。固件下载和烧录事件可能先于构建统计到达，按任务串行关联并核对归属，不重复累计访客计数。

1. **单任务日志流（`GET /v1/jobs/{id}/events`）**：按会话或租户隔离，支持 `Last-Event-ID` 断线重放。缓存自愈事件和任务成功状态在同一个数据库事务里提交，避免前端收到异常事件但任务其实失败了。
2. **全站队列流（`GET /v1/queue/stream` 与 `GET /v1/queue/status`）**：
   - 服务端用一个共享的 `queueStreamHub` 扇出给所有打开网页的浏览器。没人打开网页时不查库；有人连着时每 `400ms` 查一次计数，提交或取消任务时会立刻唤醒推送，数字没变就不发空消息。
   - 定时发 `heartbeat` 刷新页面时间戳，也能避免被代理当空闲连接掐断；如果查库短暂失败，不往前端发假的 0（`/v1/queue/status` 直接返 `503`）。
   - 服务关闭时主动断开 SSE 订阅，重启不会卡住。

## 3. ESP32 双内核共存

JetStream 的显式版本任务按架构和 Core 分发。例如 `acbe.jobs.esp32_xtensa.core.4_0_0` 只供装有 4.0.0 的 Xtensa Worker 拉取。API 直发和数据库 outbox 补发使用相同版本及消息 ID。旧任务和无版本任务仍走原来的架构主题。不同版本共用本机原有槽位上限，在取得槽位前只续消息、不领取数据库租约。真正领取前还要核对数据库中的板型与工具链。

API 用独立的 `_ACBE.ready.*` 前缀探测版本是否在线（NATS 权限需覆盖该前缀下的多层主题及请求回复）。只有明确无响应者时才拒绝新提交并返回 503；已有幂等任务不受影响。探测不是容量预留，节点在提交后下线时，已排队任务仍需等同版本节点恢复。代理断连等不确定故障保留 outbox 重试。观测 `acbe_route_mismatches_total`、`acbe_job_write_retries_total` 和队列积压。

升级先启动匹配所有开放版本的新版 Worker，再更新 API。回滚先恢复旧 API，待版本队列清空后再撤下新版 Worker。不要删除旧消费者或清空流。作业写入在锁定行后用数据库时钟校验租约；提交结果不明时重新投递并检查数据库状态，仍在运行的租约由回收器兜底。

配置 `ACBE_ESP32_CORES=3.3.13,4.0.0` 和 `ACBE_ESP32_CORE_DIRS` 后，两套工具链放在各自独立的目录里：
- **`3.3.13`（ESP-IDF 5.5，默认）**：保留老的 `BLEDevice.h` / `BLEServer.h` / `BLE2902.h` 和 `FastLED` 等生态库兼容性。
- **`4.0.0`（ESP-IDF 6）**：提供新版 `BLE.h` 和 Matter 支持。
- 各 SDK 的库目录可分别维护。库目录以部署内容为准，不能把 `/v1/libraries` 的总条目数视为每个架构都兼容的库数。`core.a`、库归档、PCH 和 Split-Link 底座必须匹配当前构建环境。

## 4. 编译加速与兼容边界

### 快速路径与回退
1. **预编译 `core.a` 和第三方库缓存**：库缓存命中时按文件核对 `.a` / `.o` 的名称、大小和 SHA-256。运行时缓存和自定义配置缓存损坏后重新编译；旧离线库缺少摘要时跳过该条目，可用新版 `prepare-fastpath.sh` 重新制作离线包。
2. **分区同时影响编译与打包**：`PartitionScheme` 按 SDK 的 `build.partitions` 映射生成 `ARDUINO_PARTITION_*`，参与动态配置、编译单元与底座选择。变更分区会移除默认宏；无法确认配置时回退 CLI。API 校验 Flash 和分区组合，Worker 检查合并镜像的所有分区末地址，浏览器写入前再核对芯片、镜像头和实物容量。
3. **动态 PCH**：优先匹配完整的头文件组合和依赖摘要；未命中时可复用符合条件的已缓存子集，补建完整组合的工作留到后台。前置宏、用户覆盖配置等可能让本次编译跳过 PCH。
4. **明确语法错误直接返回**：用户代码写错导致编译失败时直接把报错返回，不再白白重跑一次 `arduino-cli`。

### 实验性：ESP32 Split-Link（默认关闭：`ACBE_SPLIT_LINK_MODE=off`）
- 所有架构的构建哈希都包含 `BuildSemanticVersion`。预处理、依赖解析、编译宏、链接或打包语义变化时必须递增；若中间对象的生成方式改变，还须更新相应对象缓存键。历史无此字段的清单按版本 0 验证，不进入新版本成品缓存。
- ESP32 构建清单的 `link_policy` 区分 `standard` 与 `split-allowed`，两者以及历史无策略清单的构建哈希各自独立。旧清单仍可验证，升级后首次 ESP32 构建需要重新填充缓存。缓存中的 `link_mode` 是实际链接结果，允许分体链接时仍可能得到标准固件。
- **做法**：提前把每个板型 × 内核的基础运行时链接成三档底座（`split/core`、`split/wifi`、`split/ble`，均保留完整 `libpthread.a`），在线编译时分析用户代码和第三方库的 ELF 符号，选能满足依赖的最小底座，用 `ld --just-symbols` 只链增量部分再拼成镜像。
- **要注意的限制**：
  1. 底座给用户代码预留的静态内存空间有限（目前 `32 KiB` 静态 RAM、`8 KiB` IRAM），超出或者用到不支持的段（比如 `RTC_DATA_ATTR`）以及底座里没有的符号时，会自动退回标准全量链接。
  2. 用户 `.data` 复制和 C++ 全局构造函数是通过底座里的 constructor 钩子手动触发的，启动时序和官方完整链接不完全一致。
  3. **`esptool image-info` 校验通过只说明镜像格式没坏，不代表所有外设在真机上表现都和标准编译 100% 一样**。所以源码默认把它关掉，建议只对自己实机测过的板型用 `allowlist` 开启；前端和 API 也都留了 `standard_link` 开关可以随时切回标准链接。
- **回归验证**
  - [Espressif QEMU 预热后检查](../tools/board-regress/README.md)比对启动、全局构造、内存初值、中断和定时器。3.3.13 底座已移除会触发新旧 RMT 驱动冲突的旧接口强引用，原有环境须重建底座才生效。
  - [实板包](../tools/board-regress/HARDWARE.md)使用独立工程标签，标准链接回退不计为分体通过。
  - 对放开到 `allowlist` 的板型做实体板回归（WiFi/HTTP、BLE、I2C/SPI 屏幕、GPIO 中断、NeoPixel、深度睡眠）。

### 参数变化、库复用与预热

1. [快速路径](../internal/compiler/fastpath.go)优先查找当前参数的库产物。工程中的库配置覆盖文件（如 `User_Setup.h`）走独立路径，不参与普通库复用。
2. 对允许增量派生的 ESP32 参数组合，[兼容性分析](../internal/compiler/compat_accel.go)检查编译选项、依赖头、库头和源文件。已审计 SDK 内，带内容及依赖摘要的库可缓存受影响单元列表（含空集，最多 1024 个索引）。键含环境、板型、两份编译参数签名、选项、库标识与内容摘要、依赖摘要、包含路径及源文件顺序。每个 Runner 最多 256 项，满后逐项淘汰，重启失效。读取失败或分析不确定时不写缓存。
3. 分析命中不等于库存在。[库缓存](../internal/compiler/libcache.go)仍需验证产物；不同条件下重新分析、派生部分对象或完整编译。单独的启发式继承开关 `ACBE_HEURISTIC_LIB_INHERIT` 默认关闭。
4. 默认 ESP32 SDK 安装了 `user/libraries/U8g2/src/U8g2lib.h` 时，[预热任务](../cmd/worker-agent/presets.go)为 S3 N16R8 增加独立的 OLED 示例。它与前台共享兼容性结论，不使用用户源码。成功分体链接后可保存 `libU8g2.a` 和元数据，使用独立快照，不覆盖 NeoPixel 或基本板卡 PCH。
5. [快照恢复](../internal/compiler/preset_store.go)按 SDK、环境摘要和目录键匹配，验证后原子发布；不匹配或损坏走正常构建。U8g2 大型 PCH 仍在运行缓存内，受磁盘压力和回收策略约束。空闲预热并不保证任意新库首次请求都快。

6. [重型库预编译](../cmd/worker-agent/libraries.go)使用审计过的默认配置、库自身依赖闭包与线上相同的归档键，不要求分体链接。对 U8g2 另用与前台相同的规划器生成 PCH。动态配置命中零受影响单元的分析结果后，若基础归档仍通过校验，可在冷库分类之前直接采用，减少一次沙箱启动。
7. LVGL 的默认配置位于库的内容摘要范围内。工程提供 `lv_conf.h` 时，库与草图都优先搜索工程目录，禁用默认库的动态 PCH，产物进入独立的 `override-libs`。修改头文件会改变键，修改草图函数仍可复用原配置。

### 编译耗时从哪里来

[编译器](../internal/compiler/fastpath.go)记录板卡配置、依赖与归档查找、预处理、草图、额外等库、自定义库、链接和打包等时间。草图与链接在同一个沙箱执行时，使用 shell 内建命令创建阶段标记，不额外启动计时进程。单库任务可能并行，不能将它们的耗时相加；额外等库只计草图结束后仍在等库的时间。重试前的时间单列。CLI 路径只报告准备与回退、CLI 调用和固件读取，不猜测内部链接耗时。

[结构化记录](../internal/buildtrace/stages.go)经 Worker 写入 `analytics_build_facts.compile_stages`，库状态按已有库名列表顺序对应，最多 32 项。仅记录耗时、计数及有限状态，不新存工程代码、文件路径或日志。不在公开编译响应中暴露这些字段；旧记录、未完成的快速路径与整包缓存命中不会产生虚假的分段数据。

### 不同平台的增量边界

开启 `ACBE_INCREMENTAL` 后，工程编译单元与公共库归档分开管理。前者按任务所有者、环境和工程输入隔离，不能以同名文件代替内容判断。AVR / ESP32 见 [units.go](../internal/compiler/units.go)，Blue Pill 见 [STM32 种子](../internal/compiler/stm32_seed.go) 和 [增量路径](../internal/compiler/stm32_incremental.go)，其他平台见 [扩展板 CLI 路径](../internal/compiler/extended_incremental.go)。不要把 ESP32 的 Split-Link 命中率当作所有平台的加速指标。

## 5. 单机升级与回归

1. 暂停定时 GC，等当前清理结束。备份数据库后先启动新版 API，确认迁移已为 `artifact_cache_index` 增加 `link_mode` 字段，再切换 Worker。旧 Worker 不认识新缓存策略，切换期间应先排空旧任务。
2. 本地存储下，Worker 从读取缓存或发布 BoM 起，直到终态提交完成，持有存储目录共享锁；GC 在读取引用快照前取得排他锁，完成磁盘清理后释放。所有 Worker 和 GC 必须使用同一存储根目录及支持目录锁的文件系统。全部换新后再恢复定时 GC；回滚到旧版时不要混跑新旧清理程序。
3. 网页只在浏览器验证任务摘要与固件长度后允许下载或烧录。需使用支持 Web Crypto 的环境；客户端回归可用 Node.js 22 执行 `node --test internal/web/firmware_test.mjs`。
