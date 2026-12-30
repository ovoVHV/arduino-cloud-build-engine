# CK Arduino Studio

一个跑在浏览器里的 Arduino / ESP32 在线编译和烧录工具，后端用 Go 写，前端直接打包在二进制里。

在线试用：<https://goodicc.shop>（电脑端用 Chrome / Edge 支持 WebSerial 直刷；安卓手机和平板接 OTG 数据线可用 Chrome / Edge 通过 WebUSB 直刷）

> **开源与商用说明**：本项目代码全部开放，**学校、个人及非营利教学/DIY 可免费使用、修改和部署，注明项目来源即可**；**禁止未经授权的任何商业用途**（含商业公司、收费教培、付费平台、硬件套件捆绑等），商用请务必先联系作者授权（QQ `1302600171` / 邮箱 `1302600171@qq.com`）。详见 [LICENSE](./LICENSE)。

## 为什么做这个

带课或者换电脑写 Arduino / ESP32 时，本地装 IDE、下几个 G 的 ESP32 开发板包、解决库版本冲突一直挺折腾人的。这个项目的目标很简单：打开网页就能写代码，点编译交给服务器跑，编好直接通过浏览器把固件烧进开发板，顺手还能复位和看串口，本地什么都不用装。

## 主要功能

单机部署和升级请看[单机 Worker 运维与验收](./docs/SINGLE_NODE_OPERATIONS.md)，其中包含编译调度、动态底座故障恢复、启动审计、可重建缓存限额和只读面板的使用说明。

- **网页编辑器**：多文件工程管理（`.ino` / `.h` / `.cpp` / `.c`，支持可折叠侧边栏、拖拽调高、行内新建/重命名、文件筛选与标签快速切换）、C++ 语法高亮、括号与引号自动补全/智能跳过/匹配高亮（保留原生 `Ctrl+Z` 撤销）、暗色/亮色主题、常用示例模板，编译报错后点一下错误行可以直接跳到对应源码位置。
- **浏览器直连硬件（电脑 WebSerial + 安卓 OTG WebUSB）**：内置 `esptool-js` 和 AVR STK500v1 烧录器，支持一键烧录、DTR/RTS 硬件复位和串口监视器；同时内建了纯 JS 的 WebUSB 串口驱动层（适配 CH340/CH341、CP2102/CP210x、CH343/CH9102、FT232 及标准 USB CDC-ACM 如 ESP32 原生 USB / Uno ATmega16U2）以及手机/平板响应式布局，安卓端插上 OTG 线就能在网页里直接烧录和看串口（iOS/iPadOS 受系统限制仅支持编写、编译和下载固件）。
- **ESP32 双内核切换**：可以同时挂 `3.3.13`（ESP-IDF 5.5，兼容 `BLEDevice`、`FastLED` 等老生态库）和 `4.0.0`（ESP-IDF 6）两套工具链，在页面上直接切，缓存各自独立，不会互相污染。
- **132 个预装常用库**：覆盖常见传感器、屏幕（`TFT_eSPI`、`U8g2`、`Adafruit_SSD1306`）、灯带（`FastLED`、`NeoPixel`）、网络和通信库（`ArduinoJson`、`PubSubClient`、`ESPAsyncWebServer`、BLE 等），侧边栏搜索后点一下就能插入 `#include`；没找到想要的库也可以直接在页面里点「没有想要的库？联系作者兼容」提交申请。
- **板卡参数配置**：按内核完整对齐官方 `boards.txt` 选项（Flash 大小/模式/频率、分区表、PSRAM、USB-CDC/USBMode、主频、Core Debug、Loop/Events Core、烧录擦除策略等），内置 `ESP32-S3 N16R8`、`ESP32-C3 SuperMini` 等一键预设，实时拼出对应 FQBN。
- **实时队列状态**：顶部状态栏通过 SSE（`/v1/queue/stream`）实时显示当前各板型池的排队和编译情况。

## 保存和带走项目

编辑器标签栏右侧显示当前保存状态。编辑后自动保存，也可以按 `Ctrl+S`（Mac 上为 `⌘S`）。显示“已保存”表示当前浏览器的 IndexedDB 已写入成功。刷新会打开上次使用的项目，首次升级会读取旧版浏览器中的草稿，包括内容为空的主文件。

- 点击「项目」可以改名、另存为、新建或打开其他项目。示例模板会单独新建项目。两个标签页同时编辑时，发生版本冲突的修改会另存为副本。
- 换设备前选择「项目 → 导出完整项目」，将 `.ckproj.json` 文件带到另一台设备再导入。文件包含源码、当前标签、板型、内核版本和编译选项。只要当前文件可点「下载当前源码」。导入单个 `.ino` 会将其作为新项目的 `sketch.ino`。
- 项目保存在此设备、此浏览器配置和当前站点下，不会随账号同步。清除站点数据、关闭隐私窗口或系统回收存储可能导致项目丢失。出现“未保存”时，请先导出完整项目。共用电脑请注意源码隐私，分享前请移除 Wi-Fi 密码等敏感内容。

## 支持的开发板

| 开发板 | Base FQBN | 架构池 | 内核版本 | 产物 / 烧录方式 |
| --- | --- | --- | --- | --- |
| Arduino Uno / Nano / Mega 1280 | `arduino:avr:{uno,nano,mega}` | `avr` | `1.8.8` | `.hex` / STK500v1 |
| Arduino Mega 2560 | `arduino:avr:mega`（默认 CPU） | `avr` | `1.8.8` | `.hex` / 桌面 Web Serial，STK500v2 115200，写后读回（测试中） |
| [STM32F103C8T6 Blue Pill](docs/STM32_BLUE_PILL.md)（实验，默认关闭） | `STMicroelectronics:stm32:GenF1` | `stm32` | `2.12.0` | `.bin` (`0x08000000`) / Web Serial + 3.3V USB-TTL |
| ESP32 / S2 / S3 | `esp32:esp32:{esp32,esp32s2,esp32s3}` | `esp32_xtensa` | `3.3.13`（默认） / `4.0.0` | `.merged.bin` (`0x0`) / `esptool-js` |
| ESP32-C3 / C5 / C6 | `esp32:esp32:{esp32c3,esp32c5,esp32c6}` | `esp32_riscv` | `3.3.13`（默认） / `4.0.0` | `.merged.bin` (`0x0`) / `esptool-js` |

Mega 2560 直刷需使用原厂兼容引导程序，确认后覆盖原程序。应用区上限 248 KiB，保留最后 8 KiB 引导区。部分版本只自动擦除前 240 KiB，高地址需额外擦除时会在写入前停止。网页不修改熔丝或 EEPROM；手机或不支持 Web Serial 的浏览器可下载 HEX。读回一致不代表程序已运行。

## 架构简述

程序拆成了两个主要进程，中间用 PostgreSQL、NATS JetStream 和对象存储（本地目录 / S3 / MinIO / OSS）串起来：

```text
浏览器 (Web IDE + WebSerial + SSE)
        │
        ▼
  api-server ────► PostgreSQL（任务状态、缓存索引、并发限额）
        │    ────► 本地目录 / S3 / MinIO（固件与构建清单）
        ▼
  NATS JetStream（按 avr / esp32_riscv / esp32_xtensa 分队列）
        │
        ▼
  worker-agent（bubblewrap 禁网沙箱 + cgroup v2 限资源 + tmpfs）
```

- **为什么这样拆**：`api-server` 不带任何编译器，只管收请求、推日志、下固件；真正耗 CPU 和内存的编译都在 `worker-agent` 里做，挂掉重启后未完成的任务会自动重新调度。单机 4 核 4G 可以把它们全跑在一台机器上，后面流量大了也可以按板型单独加编译节点。
- **隔离与校验**：每次编译跑在独立的 `tmpfs` 临时目录里，用 `bubblewrap` 断网并只读挂载工具链，再套一层 `cgroup v2` 限制内存和 CPU；固件从生成到下载全程校验 SHA-256，防止传坏或被截断。
- **权限与限流**：
  - 默认不需要登录，打开网页时服务端自动签一个 `HttpOnly` 签名 Cookie，把不同用户的任务隔开（互相看不了状态、下不了固件、也取消不了别人的任务）。
  - 如果要接入自己的后台或做多租户，可以配 `ACBE_API_KEYS` 并打开 `ACBE_REQUIRE_AUTH=true`，强制走 `Authorization: Bearer` 或 `X-API-Key`。
  - 默认带了按会话和按 IP 的限流、在途任务数上限（单会话默认 3 个）以及总队列上限（默认 500），防止有人把机器打死。

## 关于编译速度与实验性功能

在一台普通的 **4 核 4G** 服务器上，日常单次编译（未命中固件缓存时）大概是：AVR 1 秒左右，ESP32 常见项目几秒到十几秒；同一份代码和配置重复编译会直接命中固件缓存秒出。多人同时提交时会按槽位排队处理，不会 OOM。更详细的并发测试记录和说明放在 [docs/BENCHMARKS.md](./docs/BENCHMARKS.md)。

这里有两项容易混淆的开关，源码里的默认行为说清楚：

- **预编译核心库、单文件级增量库派生、改分区/Flash 参数免重编**：**默认开启**，与官方 `arduino-cli` 语义一致；切换 `CPUFreq`、`CDCOnBoot`、`LoopCore`、`EventsCore`、`DebugLevel` 或 S3/S2 PSRAM 时，只重编真正受宏影响的少数 `.o` 文件（例如 `U8g2` 仅重编 `1/134`、`core:WiFi` 仅重编 `1/8`），同时所有后台预热统一后置串行，不抢占前台编译。
- **ESP32 Split-Link 与动态板参 Split-Link（`ACBE_SPLIT_LINK_MODE`）**：**源码默认关闭（`off`）**。它的思路是提前把底层 SDK 链接好，编译时只链用户代码再拼出镜像，并支持为自定义硬件配置（如 `S3 N16R8` 的 `PSRAM=opi + CDCOnBoot=cdc`、`C3 SuperMini` 等）在后台异步生成对应分体底座；ESP32 / C3 / C5 / C6 / S3 均已通过 Espressif QEMU 启动验真（含全局 C++ 构造顺序、`.data/.bss` 与 `analogRead` 安全回退）。S2 在 Wokwi 上使用同源码比对两种链接的启动标记。C5 额外验证 4 MiB 模拟 PSRAM 的分配和读写。如果要开，建议用 `allowlist` 按实测板型逐步放开；前端配置里也保留了「标准链接模式」开关，随时可一键切回标准链接。
- **跨编译参数的库继承（`ACBE_HEURISTIC_LIB_INHERIT`）**：**默认关闭（`false`）**，不同编译宏默认各自独立缓存，减少奇奇怪怪的宏兼容坑。

更多实现细节和已知边界见 [docs/ARCHITECTURE.md](./docs/ARCHITECTURE.md)。

## 快速开始

### 跑测试

```bash
go vet ./...
go test -count=1 ./...
go test -race -count=1 ./...
node --test internal/web/*_test.mjs
```

可选的浏览器回归测试需要 Node.js 22、`playwright-core` 和 Chromium。设置 `CHROME_BIN` 为浏览器可执行文件路径，运行 `node internal/web/projects.browser.mjs`。测试通过隔离的浏览器上下文和模拟接口验证项目保存，无需连接生产服务。

### 本地 Docker 跑着调试

仓库里的 [`deploy/docker-compose.yml`](./deploy/docker-compose.yml) 会把 PostgreSQL、NATS、MinIO、API 和 Worker 都在本机 `127.0.0.1` 拉起来：

```bash
cp deploy/.env.example deploy/.env
# 把 deploy/.env 里的默认密码和 ACBE_SESSION_SECRET 换掉
docker compose --env-file deploy/.env -f deploy/docker-compose.yml up --build
```

> 容器里套 `bubblewrap` 需要放宽安全策略，所以这份 compose 只适合本地开发和联调，不要直接暴露到公网当生产用。

### Linux 宿主机部署

线上建议直接用 Ubuntu 22.04+（内核开 cgroup v2）配 `systemd` 跑：

1. 安装脚本和环境准备可以参考 [`deploy/scripts/install-single-node-4c4g.sh`](./deploy/scripts/install-single-node-4c4g.sh)。
2. 反向代理和自动 HTTPS 可以参考 [`deploy/caddy/acbe.caddy.example`](./deploy/caddy/acbe.caddy.example)。
3. 生产环境记得在 `/etc/acbe/env` 里配一个固定的 `ACBE_SESSION_SECRET`（32 字节以上随机字符串），不然重启服务后在线用户的 Cookie 会失效。
4. 需要 ESP32 双内核的话，配置 `ACBE_ESP32_CORES=3.3.13,4.0.0` 和 `ACBE_ESP32_CORE_DIRS` 指向各自的工具链目录即可。
5. 滚动升级和回滚步骤见 [`deploy/PHASE3B_ROLLBACK_AND_RUNBOOK.md`](./deploy/PHASE3B_ROLLBACK_AND_RUNBOOK.md)。

## 常用接口

| 接口 | 说明 |
| --- | --- |
| `GET /` | 网页 IDE |
| `GET /v1/boards` | 板型列表、ESP32 可选内核与配置项 |
| `GET /v1/libraries` | 预装第三方库列表 |
| `POST /v1/library-requests` | 提交缺失第三方库的兼容申请（带限流与参数校验） |
| `GET /v1/library-requests` | 查看收到的库兼容申请（仅管理员 API Key） |
| `GET /v1/queue/status` | 当前排队和编译数快照 |
| `GET /v1/queue/stream` | 实时队列状态 SSE 推送 |
| `POST /v1/jobs` | 提交编译（支持 `code`/`files`、`fqbn`、`core_version`、`board_options`、`no_cache`、`standard_link`、`?wait_ms=`、`wait_compile=1`） |
| `GET /v1/jobs/{id}` | 查询单个任务状态 |
| `GET /v1/jobs/{id}/events` | 单个任务编译日志 SSE 流（支持 `Last-Event-ID` 断线续传） |
| `GET /v1/jobs/{id}/firmware` | 下载固件（服务端校验 SHA-256，支持 `gzip`） |
| `POST /v1/jobs/{id}/cancel` | 取消未完成的任务 |
| `GET /v1/bom/{digest}` | 查看对应构建的环境与依赖清单 |
| `GET /healthz`, `/readyz`, `/metrics` | 健康检查与 Prometheus 指标 |

网页默认对非强制标准链接的任务使用 `?wait_ms=900&wait_compile=1`。即使跳过固件缓存，短编译也可以在同一次 POST 中返回终态。`wait_ms` 上限为 1000 毫秒，只限制提交后的额外等待。单独传 `wait_ms` 仍只等缓存命中。收到 HTTP 202 后使用任务号跟踪进度，网页在 SSE 静默 1.5 秒后查询状态，逐步退避至 5 秒，不重复提交。

结果里的“入队等待”从创建计至首次领取，包含在“服务端总计”内。“端到端”从浏览器提交计至收到任务结果，不含后续固件下载与烧录。“耗时”日志单独记录提交往返、API 处理和提交后等待。API 处理计入提交往返，任务计时外的耗时也可能包含浏览器调度、代理、连接和通知延迟。

浏览器的“提交链路”日志根据 Resource Timing 显示协议、DNS、连接、TLS、请求至首字节和响应接收耗时。连接复用时部分耗时为零，TLS 已计入连接时间。请求至首字节包括服务端处理。浏览器未提供记录时省略相应项。固件下载、浏览器 SHA-256 校验另计。测量留在当前页面。

### 单机加速与回退

`deploy/scripts/roll-worker.sh` 面向当前双内核 Linux 主机。脚本在旧 Worker 仍可接单时，以候选版本完成环境审计和离线试编，通过后再滚动切换。运行时的默认开关保持关闭，脚本为常驻进程配置以下设置。

| 设置 | 生效范围 |
|---|---|
| `ACBE_PRESET_DIR=/var/cache/acbe-worker-presets` | 固定预设为默认内核上的 S3 N16R8（含 Adafruit NeoPixel）和 C3 SuperMini。独立目录保存分体底座、动态配置、预编译头和相关库。按环境和配置匹配，SHA-256 验证完成后通过目录重命名发布。缺失、损坏或不匹配时按正常流程生成，首次生成仍需时间。 |
| `ACBE_WARM_PRESETS=true` | 空闲时刷新固定预设，约每 30 分钟选取至多 2 组额外板参。统计近 7 天、默认内核最近 512 条符合条件的成功记录，要求同组合至少 3 次、涉及至少 2 个任务所有者。只使用允许的板型和选项，试编内置代码。启用 cgroup v2 后，预热沙箱的 CPU 上限为 1 个逻辑核，权重为 10。单槽、繁忙、缩容或磁盘达到 85% 时跳过新的后台预热。 |
| `ACBE_INCREMENTAL=true` | 工程包含额外的 `.cpp` 或 `.c` 时，在 bubblewrap 内使用 `/usr/bin/ccache` 4.x，每次重新预处理。未使用预编译头时，合并后的主 `.ino` 也参与复用。日志 `units=命中数/参与缓存的编译单元数`。按任务所有者、环境和完整板参隔离，Runner 内存最多 32 MiB 结果数据，单组 4 MiB，20 分钟未使用在下次查询时清理。强制标准链接、无用户标识或缺少 ccache 时跳过。 |
| `ACBE_ADAPTIVE_SLOTS=true` | 每 2 秒读取 Linux 可用内存和 CPU、内存压力。持续过载时逐步降低准入并发，内存严重不足时降至 1 槽，连续 6 次采样恢复正常再逐槽增加，始终遵守 `-max-compiles`。已有任务自然完成。可从运维页和 `acbe_compile_slot_limit` 观察。 |

同一 Worker 进程的同一架构池内，相同构建指纹的并发请求首次未命中固件缓存时，后续任务在申请编译槽前等待首个任务发布。等待期间保留各自租约和消费线程，完成后独立查询并校验固件，不共享用户日志。首个任务失败或等待超时且缓存仍未命中时，恢复正常编译。`no_cache` 和 `standard_link` 不参与合并。可用 `acbe_build_join_wait_seconds` 查看等待时间，成功复用时记录 `artifact_joined`。

单独预建时，在与目标服务相同的工具链挂载和环境变量下执行 `acbe-worker-agent -prepare-presets -preset-dir /var/cache/acbe-worker-presets -runtime-gc report`。命令无需连接数据库或消息队列，无需创建用户任务。预建目录应位于沙箱与运行缓存目录之外，仅服务账户可写。回退时可分别关闭开关，清空 `ACBE_PRESET_DIR` 可停用恢复。更新常驻服务的 systemd 配置后需重新加载并重启服务。

<details>
<summary>curl 调用示例</summary>

```bash
# 短编译可直接返回终态，未完成时返回 202 和任务号
curl -sS -c cookies.txt -X POST "https://goodicc.shop/v1/jobs?wait_ms=900&wait_compile=1" \
  -H "Content-Type: application/json" \
  -d '{
    "fqbn": "esp32:esp32:esp32",
    "core_version": "3.3.13",
    "code": "void setup(){ Serial.begin(115200); }\nvoid loop(){ delay(1000); }\n"
  }'

# 用同一个 Cookie 下载固件
curl -sS -b cookies.txt "https://goodicc.shop/v1/jobs/<job_id>/firmware" -o firmware.merged.bin
```

</details>

## 目录结构

```text
cmd/
  api-server/       # HTTP / SSE / 网页服务端
  worker-agent/     # 沙箱编译进程
  acbe-gc/          # 过期任务与存储清理工具
  loadtest/         # 并发测试脚本
  a1-verify/        # 构建一致性检查工具
internal/
  api/              # 路由、鉴权、限流、队列 SSE 推送
  boards/           # 板型白名单、配置项和双内核路径
  bom/              # 构建环境清单记录与校验
  compiler/         # 编译流程、纯 Go 镜像打包、PCH 缓存与 Split-Link
  jobs/             # 任务状态机、PG 存储、并发限额与崩溃恢复
  queue/            # NATS JetStream 封装
  sandbox/          # bubblewrap + cgroup v2 沙箱
  storage/          # 本地 / S3 / MinIO / OSS 存储适配
  web/              # 嵌入的网页 IDE 和 WebSerial 烧录代码
  worker/           # 任务拉取、优先级调度与坏缓存自愈
deploy/             # systemd、Caddy、Docker Compose、部署脚本和运维手册
docs/               # 架构边界说明、测试记录和后续计划（ROADMAP.md）
phase2-baseline/    # 早期 Phase-2 只读基线存档（不再改动）
```

## 后续计划（待办备忘）

详细清单记在 [docs/ROADMAP.md](./docs/ROADMAP.md)，主要包括：

- 用[实板回归工具](./tools/board-regress/HARDWARE.md)补齐各开发板实体硬件验证（WiFi、BLE、屏幕、深睡与 C5 PSRAM 诊断；S3/C6 分体 QEMU 启动问题已修复并开放）；
- 持续处理大家通过网页提交的第三方库兼容申请，跟进 `FastLED` 等上游库的新芯片适配；
- 按需扩更多开发板（如 RP2040 / STM32 / ESP8266）以及云端工程保存/分享；
- 以后单机撑不住、准备加第二台主机时，再切共享对象存储（S3 / R2 / OSS / MinIO）并把多机断网恢复与多 API 切换验证补齐。

## 联系与反馈

- 缺少常用库或遇到兼容问题：可以直接在网页侧边栏点「没有想要的库？联系作者兼容」在线提交，或者直接联系作者 QQ **`1302600171`**（邮箱 `1302600171@qq.com`），也欢迎在 GitHub 提 Issue / PR。

## 开源与授权协议

本项目采用 **[CK Arduino Studio 非商用署名源码开放许可协议 v1.0](./LICENSE)**，核心规则如下：

| 使用场景 | 是否允许 | 要求 |
| --- | --- | --- |
| 个人学习、DIY 电子制作、非营利开源/展示项目 | ✅ 免费允许 | 保留版权声明并注明项目来源 |
| 学校、高校实验室、公益/非营利课堂教学与校内免费部署 | ✅ 免费允许 | 保留版权声明并注明项目来源 |
| 商业公司、收费教培机构、商业外包/接单、付费 SaaS/云服务、硬件开发板/套件捆绑售卖等任何营利性商业用途 | ❌ 禁止直接使用 | **必须提前联系作者获取书面商业授权** |

- **注明项目来源示例**：在项目文档、关于页面或部署站点页脚标注 `基于 CK Arduino Studio (https://github.com/ovoVHV/arduino-cloud-build-engine)`。
- **商业授权联系**：QQ **`1302600171`** · 邮箱 **`1302600171@qq.com`**。
- **第三方组件**：项目引用的第三方开源组件（如 `esptool-js`、`pako`、Go 依赖模块及预装 Arduino 社区库）分别遵循其各自原有协议。
