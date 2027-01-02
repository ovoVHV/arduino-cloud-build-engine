# CK Arduino Studio

**在浏览器里写 Arduino 工程，交给 Linux 服务器编译，再用浏览器把固件写进手边的开发板。**

[打开在线编辑器](https://goodicc.shop/) · [板卡与烧录](#板卡与烧录) · [系统架构](#系统架构) · [自己部署](#自己部署) · [API 示例](#api-示例) · [授权](#授权)

不必在每台学生机上安装 Arduino IDE、下载 ESP32 工具链或反复配库。服务器维护工具链和常用库，浏览器负责编辑、保存、下载和连接硬件。没有开发板也可以先编译并下载固件。

> **授权提示**：本仓库公开源码，采用[非商用署名许可](LICENSE)。个人学习、非营利教学等按许可使用并注明来源；商业用途需事先取得书面授权。

## 第一次使用

1. 打开[编辑器](https://goodicc.shop/)，选择实际板型。用 ESP32-S3 N16R8 时，核对 Flash、PSRAM、分区和 USB 设置；同一芯片的不同模组不一定共用一套参数。
2. 打开示例，或在工程文件区新建 `sketch.ino`、`.h` 和 `.cpp`。自己的头文件放在工程里，用 `#include "Display.h"`；预装库在库目录中搜索，用 `#include <U8g2lib.h>`。缺库可以提交兼容申请。
3. 点编译，查看错误定位、Flash / RAM 占用和耗时。成功后可以只下载固件，也可以连接数据线，选择设备并确认烧录。
4. 在串口监视器中选择与 `Serial.begin(...)` 一致的波特率。**编译成功、写入完成、程序实际运行是三个不同的检查点。**

项目自动保存在当前浏览器的 IndexedDB，**不是云端同步盘**。换设备、清理站点数据或离开公用电脑前，先导出完整的 `.ckproj.json`。提交编译会把工程源文件发送给服务器；请勿在共享示例中写入真实密码或访问令牌。

### 限时分享

在顶部点「分享」，手机上从「更多 → 我的项目 → 分享项目」进入。检查所有源码和积木中的密码、令牌、个人信息，选择 **5 / 10 / 30 天** 后生成链接。长期或永久分享请联系作者。分享是固定快照，原工程后续编辑不会更新链接。

- 持链接者无需登录即可取得副本。浏览器在本机新建项目，沿用源码、板型、Core、配置和积木；预装库仍由服务器根据源码引用解析，不打包 SDK 或固件。积木预览只分享当前编译内容，不附带受保护的手写原稿。打开不会自动提交编译或连接设备。
- 在创建链接的浏览器里展开「此浏览器创建的链接」可复制或提前撤销。清除站点数据会丢失撤销凭据。过期或撤销只阻止后续读取，不能收回对方保存的副本。
- 自部署需要 PostgreSQL。API 启动时创建独立的 `project_shares` 表，内存模式隐藏分享入口。所有实例使用相同且持久的 `ACBE_SESSION_SECRET`。反向代理应覆盖客户端转发地址，勿将未受信任的代理接入可信网络。不要记录分享请求体。
- 创建、读取、撤销分别使用 `POST /v1/shares`、`POST /v1/shares/open`、`POST /v1/shares/revoke`。创建接受 `{days, project}`，其中 `project` 为完整的 CK 项目对象；读取只需 `{id}`，撤销需要 `{id, revoke}`。链接使用 URL 片段，不包含撤销凭据。
- 每 24 小时同一会话最多 5 次、同一 IPv4 地址或 IPv6 /64 最多 10 次，全站最多 300 次；撤销不退额度。单份压缩后最多 128 KiB，最多 5,000 份、压缩内容总计 128 MiB，另计数据库索引、日志和备份。计数和写入由数据库事务串行处理，额度用完不影响编译或本地保存。
- 到期即时拒绝读取，API 每 15 分钟清理过期行。撤销时清空内容，保留计数记录到创建满 24 小时。限时分享不替代本地备份。

## 板卡与烧录

当前完整配置有 **27 个基础板型**，其中 **9 个有独立积木引脚配置**。按基础 FQBN 计数，CPU、Flash 容量、内核版本和预设不重复计数。FQBN 是工具链用于识别目标板的名称，例如 `esp32:esp32:esp32s3`。

| 板型 | 数量 | 积木 | 产物 | 浏览器写入方式 |
| --- | ---: | :---: | --- | --- |
| Arduino Uno、Nano、Mega 2560 / 1280 | 3 | 有 | `.hex` | STK500v1；Mega 2560 用桌面串口 STK500v2 |
| Leonardo、Micro、Pro / Pro Mini | 3 | 无 | `.hex` | 32U4 用 Caterina 启动串口；Pro Mini 需匹配电压的 USB 转串口 |
| ESP32 Dev Module、S2、S3、C3、C5、C6 | 6 | 有 | `.merged.bin` | 网页按有效段写入，逐段校验 |
| ESP32-CAM、DOIT DEVKIT V1、Wrover、LOLIN32、NodeMCU-32S、XIAO ESP32C3 / C6 / S3 | 8 | 无 | `.merged.bin` | 桌面串口；部分板需手动进入下载模式 |
| ESP8266 D1 mini / D1 R2、Generic、NodeMCU 1.0 | 3 | 无 | `.bin` | 桌面串口，核对 Flash 容量 |
| STM32F103C8T6 Blue Pill | 1 | 无 | `.bin` | [串口引导与 3.3 V USB-TTL](docs/STM32_BLUE_PILL.md)，应用地址 `0x08000000` |
| Arduino UNO R4 Minima、UNO R4 WiFi | 2 | 无 | `.bin` | Minima 用 WebUSB DFU；WiFi 版经板载串口写入 RA4M1 |
| Raspberry Pi Pico (RP2040) | 1 | 无 | `.uf2` | 按住 BOOTSEL 接入，选择 RPI-RP2 卷或手动拖入 UF2 |

- **选择板卡**：图形化模式的搜索、最近使用和收藏只列出已适配板卡。其他板卡保留代码模式，不借用 Uno 或 S3 的引脚表。见[板型定义](internal/boards/boards.go)和[积木配置](internal/web/static/blocks-boards.mjs)。
- **连接硬件**：优先用 HTTPS 下支持相应接口的桌面 Chrome / Edge。部分基础板型支持 Android OTG + WebUSB。需要桌面串口、DFU 或目录权限的板型有独立限制；iPhone / iPad 可走下载流程。
- **写入前**：核对型号、引导程序、电压与端口。改过代码、板参或内核后重新编译。测试中板型以[烧录条件](internal/web/static/firmware.mjs)和页面提示为准，支持编译不等于每种硬件组合都完成过实板验收。

## 系统架构

```mermaid
flowchart TB
    IDE["浏览器 IDE · 代码 / 积木 · IndexedDB"]
    Board["开发板"]
    API["api-server · 嵌入网页 / HTTP / SSE"]
    DB[("PostgreSQL · 任务 / 事件 / Outbox / 缓存索引")]
    MQ["NATS JetStream · 架构池 + Core + 板型"]
    Worker["worker-agent · 租约 / 槽位 / 调度"]
    Box["Linux 沙箱 · SDK / 编译 / 链接 / 打包"]
    Store[("本地目录或对象存储 · 固件")]
    IDE -->|"源码、板型、选项"| API
    API -->|"事件、状态、已校验固件"| IDE
    IDE <-->|"Web Serial / WebUSB / UF2"| Board
    API <-->|"事务与状态查询"| DB
    API -->|"投递及补发"| MQ
    MQ -->|"领取任务"| Worker
    Worker <-->|"续租、事件、终态"| DB
    Worker <-->|"独立工作目录"| Box
    Worker -->|"发布产物"| Store
    Store -->|"读取与校验"| API
```

### 一次编译怎样完成

1. **接收**：[API](internal/api/) 校验会话或 API Key、文件名、容量、板型和选项，并执行限流。PostgreSQL 在同一事务里写入任务和待投递记录；消息发布失败时可补发。
2. **派发**：[队列](internal/queue/)按架构池、Core 和基础板型分流。提交前明确没有匹配节点时，API 返回 `503` 和 `Retry-After`，不创建新任务。[Worker](internal/worker/) 领取租约，核对构建指纹和产物缓存。未命中时申请编译槽；租约失效的旧进程不能覆盖新结果。
3. **编译**：[编译器](internal/compiler/) 解析项目和库依赖，选择适用的快速路径或 Arduino CLI。生产环境通过 [bubblewrap 与 cgroup v2](internal/sandbox/) 隔离网络、工具链、临时目录和资源。
4. **发布**：Worker 记录[构建清单](internal/bom/)，将固件写入[存储](internal/storage/)，提交结果和事件。浏览器通过 SSE 跟踪进度，断线可按任务号恢复，不必重新提交。
5. **写入**：ESP32 在打包、命中缓存和网页写入前校验分区、引导程序及应用。Worker 用对应 Core 的 `boards.txt` 和 CSV 独立比对表内容，任务与缓存记录 `partition_sha256`。网页比对[官方工具生成的清单](internal/web/static/esp-layouts.mjs)，只写引导、分区表、实际存在的 OTA 初始化区及应用。默认跳过 NVS 和文件系统；读不到板上分区表摘要时停止，布局不一致时必须确认风险。**整片擦除、改变布局、程序主动格式化，或用其他工具把下载的合并镜像从零地址连续写入，均可能丢失数据。**

五个逻辑池是 `avr`、`esp32_xtensa`、`esp32_riscv`、`stm32` 和 `extended`。常见单机布局是前三池共用一个进程，STM32 和扩展板各用独立进程。**池数不等于主机数，也不等于并发槽数。**

### 编译为什么有快有慢

| 发生了什么 | 可以复用什么 | 仍然要做什么 |
| --- | --- | --- |
| 原样再编译 | 匹配构建指纹且校验通过的固件 | 校验并返回结果 |
| 只改一个函数或一个 `.cpp` | 可用的库归档、预编译头和未受影响的编译单元 | 处理变更和受影响的依赖，重新链接、打包 |
| 新增一个大型库 | 已安装的工具链和适用的核心 | 缓存缺失时仍须编译该库；库的数量不代表工作量 |
| 更换板参或内核 | 只复用校验通过且兼容的结果 | 重算受影响的配置、对象或镜像，不跨 SDK 盲用 |
| ESP32 默认标准链接 | 核心、库归档、预编译头和增量对象 | 按工程实际引用链接，不随预热改用通用运行时 |

`cache_hit` 指整份固件；`dynamic` 指动态预编译头（PCH）；`split-link` 指链接方式。三者独立。**跳过固件缓存不等于清空所有编译缓存。** 统计时把排队、编译、下载和真机烧录分开，别用重复下载的时间代表首编。

**把常用库的编译提前到用户提交之前。** [预编译计划](cmd/worker-agent/libraries.go)独立于 Split-Link。以下是默认 ESP32 Core `3.3.13` 和 Nano 的验证范围，需先安装对应库：

| 默认配置 | U8g2 | FastLED 3.7.8 | LVGL 8.4.0 |
| --- | --- | --- | --- |
| ESP32、ESP32-S3、ESP32-C3 | 库归档 + 预编译头 | 库归档 | 库归档 |
| Arduino Nano (AVR) | 库归档 + 预编译头 | 库归档 | 不预热 |

S3 N16R8 另有独立 OLED 预设。修改编译选项时只复用核验过的兼容结果；自带 `lv_conf.h` 时单独编译并按配置缓存。磁盘压力过高会暂停预热。后台「编译与 AI 审计」的任务详情可区分库构建、草图、链接和打包，查看每个库是新编译、命中还是继承。详见[运维与验收](docs/SINGLE_NODE_OPERATIONS.md#缓存策略)。

在[一组 OLED 重编对照](docs/BENCHMARKS.md)中，相同的三次修改、相同的预热条件，跳过成品固件缓存后，服务端编译中位数从 **3.62 秒降到 2.30 秒**。这是小样本重编数据，不是空缓存首编承诺。实现细节见[架构与缓存边界](docs/ARCHITECTURE.md)。

## 自己部署

### 只预览网页

在仓库根目录运行，Go 版本见 [go.mod](go.mod)。前端静态资源由 Go 嵌入，不需要单独启动前端构建服务。

```bash
git clone https://github.com/ovoVHV/arduino-cloud-build-engine.git
cd arduino-cloud-build-engine
go run ./cmd/api-server -addr 127.0.0.1:8080
```

打开 <http://127.0.0.1:8080/>。没有配置 PostgreSQL 和 NATS 时，API 使用进程内的任务仓库和队列。**这个命令只用于预览，不会启动编译器**，也不能让独立 Worker 读取这条进程内队列。

### 跑通开发环境

准备 Linux、Docker Compose、可用的用户命名空间，以及下载工具链所需的网络和磁盘。以下是[开发栈](deploy/docker-compose.yml)，和上面的预览服务二选一，先释放 8080 端口。

```bash
cp -n deploy/.env.example deploy/.env
# 启动前编辑 deploy/.env，替换示例口令和会话密钥
docker compose --env-file deploy/.env -f deploy/docker-compose.yml up --build
```

开发栈包含 PostgreSQL、JetStream、MinIO、API 和基础三池 Worker。首次构建镜像需要准备 SDK；日志显示 Worker 就绪后再提交示例。容器内嵌套沙箱放宽了部分隔离配置，**不要将这套 Compose 直接暴露到公网**。

### 部署到 Linux 主机

1. 在非生产目录构建二进制，并按目标池准备 SDK、库和预编译配置。参考[工具链准备](deploy/scripts/prepare-worker-env.sh)、[快速路径准备](deploy/scripts/prepare-fastpath.sh)和[单机安装脚本的前置条件](deploy/scripts/install-single-node-4c4g.sh)。配置中含绝对路径，切勿在运行中的 SDK 上覆盖安装。
2. API 与 Worker 共用 PostgreSQL、NATS JetStream 和固件存储。单机可用同一本地目录；跨主机需要共享存储和一致的环境。由反向代理终止 HTTPS，配置见 [Caddy 示例](deploy/caddy/acbe.caddy.example)。
3. 先让目标 Worker 完成 `-audit-only` 环境审计，启动并核对每个池的 `/readyz`，再在 API 开放对应板型。扩展板使用[独立 SDK](deploy/scripts/prepare-extended.sh)和[独立服务](deploy/systemd/acbe-worker-extended.service)，Blue Pill 见[专用部署说明](docs/STM32_BLUE_PILL.md)。
4. 升级前备份旧程序和配置，等队列、在途任务清零。切换后验证板卡目录、一次真实编译和固件摘要；异常时先撤下新增板型，再回退对应进程。参见[单机运维](docs/SINGLE_NODE_OPERATIONS.md)及[回滚手册](deploy/PHASE3B_ROLLBACK_AND_RUNBOOK.md)。

```bash
mkdir -p bin
go build -trimpath -o bin/api-server ./cmd/api-server
go build -trimpath -o bin/worker-agent ./cmd/worker-agent
go build -trimpath -o bin/acbe-gc ./cmd/acbe-gc
go build -trimpath -o bin/acbe-bom-pack ./cmd/acbe-bom-pack
```

| 配置 | 用途 |
| --- | --- |
| `ACBE_POSTGRES_DSN`、`ACBE_NATS_URL` | API 和 Worker 指向相同的持久化任务系统 |
| `ACBE_STORAGE_BACKEND`、`ACBE_STORAGE_DIR` | 本地目录或 S3 兼容后端；对象存储另配端点、桶和访问凭据 |
| `ACBE_SESSION_SECRET`、`ACBE_API_KEYS`、`ACBE_REQUIRE_AUTH` | 持久化浏览器会话签名；可选强制 API Key 模式会停用匿名构建 |
| `ACBE_BASE_DIR`、`ACBE_TMP_BASE` | Worker 的工具链根目录与独立 tmpfs 工作区 |
| `ACBE_ESP32_CORES`、`ACBE_ESP32_CORE_DIRS` | 单版本默认 `4.0.0`，对应安装脚本；其他 SDK 必须显式配置。多版本示例 `3.3.13,4.0.0`，首项默认；Worker 按 `版本=绝对路径` 逐项映射。详见[版本路由](docs/ARCHITECTURE.md#3-esp32-双内核共存) |
| `ACBE_ENABLE_AVR32U4`、`ACBE_ENABLE_BOARD_MODELS`、`ACBE_ENABLE_STM32`、`ACBE_ENABLE_EXTENDED_BOARDS` | 分组开放附加目标，不会自动安装工具链 |
| `ACBE_INCREMENTAL`、`ACBE_ADAPTIVE_SLOTS` | 启用适用平台的增量编译、随负载调整准入槽位 |
| `ACBE_SPLIT_LINK_MODE`、`ACBE_SPLIT_LINK_BOARDS` | ESP32 分体链接默认关闭，通用底包会增加 Flash 和静态 RAM，仅供隔离实验 |
| `ACBE_WARM_PRESETS`、`ACBE_PRESET_DIR` | 空闲预热与私有快照；快照目录应位于沙箱和运行缓存之外 |
| `ACBE_RUNTIME_GC`、`ACBE_RUNTIME_BUDGET_MB` | 运行缓存回收模式 `off / report / apply` 及预算；不负责删除用户项目 |

配置、密钥、生产数据和 SDK 不属于公开源码。不要把真实的 `.env`、Cookie、数据库备份或私钥提交到 Git。限制运维端口的可见范围，只允许可信代理转发身份头。

### 单机清单压缩与回退

Linux 本地双副本可选。先升级全部 Worker、API、GC 和离线读取工具，再启用压缩。新写入仍是普通 JSON；后台只重写冷清单，不改固件、缓存键、元数据、权限或修改时间。`.json` 路径不变，通过 gzip 文件头识别，外部脚本也需要兼容。每份先验证构建摘要和对象元数据，再逐字节校验临时文件，在发布锁内原子替换。命令可中断重跑；遇错须检查退出码。

```bash
pack=(/usr/local/bin/acbe-bom-pack -storage-dir /var/lib/acbe/storage -bom-dir /var/lib/acbe/bom)
"${pack[@]}"                         # 默认仅估算，跳过近 6 小时的文件
"${pack[@]}" -limit 128 -apply       # 低峰分批处理
```

[可选定时器](deploy/systemd/acbe-bom-pack.timer)配套[单机服务](deploy/systemd/acbe-bom-pack.service)，默认每小时第 35 分钟检查本机 acbe 数据库和默认目录。只在无排队、运行任务和近 5 分钟无提交时启动。非默认路径或数据库请先改服务配置。不能用于 S3。

**降级到不支持压缩的版本之前**：停用定时器、等压缩任务结束，暂停旧版 GC 切换。执行 `"${pack[@]}" -restore` 估算还原需要的额外空间，留足余量再运行 `"${pack[@]}" -restore -apply`。重复估算须成功且 `files=0`，方可回退 API、Worker 和 GC。还原不受文件年龄限制。

## API 示例

下面的 Bash 示例用于**自部署且已有 AVR Worker** 的服务，需要 `curl`、`jq` 和 `sha256sum`。它使用同一匿名会话提交两文件 Uno 工程，轮询到终态，再校验下载的 HEX。只预览网页时不要运行这段。

```bash
set -euo pipefail
base=http://127.0.0.1:8080
jar=$(mktemp)
trap 'rm -f "$jar"' EXIT
curl -fsS -c "$jar" "$base/v1/boards" >/dev/null
job=$(curl -fsS -b "$jar" -c "$jar" \
  -H 'Content-Type: application/json' \
  -d '{
    "fqbn": "arduino:avr:uno",
    "files": {
      "sketch.ino": "#include \"pins.h\"\nvoid setup(){pinMode(LED, OUTPUT);}\nvoid loop(){digitalWrite(LED,HIGH);delay(500);digitalWrite(LED,LOW);delay(500);}",
      "pins.h": "#pragma once\nconstexpr int LED = LED_BUILTIN;\n"
    }
  }' "$base/v1/jobs?wait_ms=900&wait_compile=1")
id=$(jq -er '.job_id' <<<"$job")
for i in {1..180}; do
  case "$(jq -r '.status' <<<"$job")" in
    succeeded) break ;;
    failed|cancelled) jq -r '.log_tail // .status' <<<"$job" >&2; exit 1 ;;
  esac
  sleep 1
  job=$(curl -fsS -b "$jar" "$base/v1/jobs/$id")
done
digest=$(jq -er 'select(.status == "succeeded") | .firmware_sha256' <<<"$job")
curl -fsS -b "$jar" "$base/v1/jobs/$id/firmware" -o blink.hex
printf '%s  blink.hex\n' "$digest" | sha256sum --check -
```

- 单文件也可传 `code`。多文件用 `files`，必须含非空的 `sketch.ino`，最多 20 个文件、合计 512 KiB。支持 `.ino`、`.h`、`.hpp`、`.c`、`.cpp`；不接收目录路径或平台保留的构建文件。
- `fqbn` 传基础板型，选项放在 `board_options`，内核用 `core_version`。用 `no_cache: true` 跳过成品缓存；ESP32 的 `standard_link: true` 强制标准链接并跳过成品及用户编译单元缓存，用于排障。
- ESP32 的 Flash 用量按校验后的 APP 长度计算，含镜像头、对齐、校验及可选摘要，不含启动区或末尾擦除填充；上限取目标 APP 分区。RAM 是构建时静态估算，不是实机剩余堆。实验分体链接计入整个预留数据区。
- ESP32 的分区菜单通过 `min_flash_mb` 提供每个选项需要的最小容量。不要为通过校验虚增 Flash；请按实物选择分区。S3 的 MSC/DFU 需要 USB-OTG，OPI Flash 仅支持 OPI PSRAM 组合。烧录前若读不出容量或芯片不符，将停止写入。
- `sketch.ino.cpp` 是 Arduino 的中间文件名，请给自行编写的 C++ 文件使用其他名称。
- `GET /v1/boards` 的兼容响应不一定列出全部板型。新版 IDE 同时发送 `X-ACBE-AVR32U4: download`、`X-ACBE-Board-Models: download`、`X-ACBE-Extended: flash-v1`，且服务端仍须启用对应组。请求头中的 `download` 是历史兼容值，不决定当前浏览器能否烧录。
- 收到 `202` 时继续跟踪原任务；不要循环 POST。多租户模式下，提交、查询和下载均使用同一授权身份。

| 接口 | 用途 |
| --- | --- |
| `GET /v1/boards`、`GET /v1/libraries` | 获取板型、选项、库与可用头文件 |
| `POST /v1/library-requests` | 提交缺库申请 |
| `POST /v1/jobs`、`GET /v1/jobs/{id}` | 提交、查询状态与构建结果 |
| `GET /v1/jobs/{id}/events` | 单任务 SSE，支持 `Last-Event-ID` |
| `POST /v1/jobs/{id}/cancel`、`GET /v1/jobs/{id}/firmware` | 取消未完成任务、下载成功产物 |
| `GET /v1/queue/status`、`GET /v1/queue/stream` | 查看队列快照或订阅变化 |
| `GET /v1/bom/{digest}` | 查看可用的构建或环境清单 |
| `GET /healthz`、`GET /readyz`、`GET /metrics` | 存活、就绪和指标；API 就绪不能代替 Worker 验收 |

## 开发与验证

从 [API 入口](cmd/api-server/main.go)、[Worker 入口](cmd/worker-agent/main.go) 或[浏览器入口](internal/web/static/app.js)开始。修改板型时同步检查[参数校验](internal/boards/)、SDK 审计、产物类型、烧录协议和积木配置；不要只增加一个下拉选项。

```bash
go vet ./...
go test -count=1 ./...
go test -race ./internal/compiler/... ./internal/worker ./cmd/worker-agent
node --test internal/web/*_test.mjs
```

浏览器测试使用 Node.js、Chromium 和 Playwright，完整启动命令见[验证工作流](.github/workflows/board-validation.yml)。真实 SDK 测试需独立工具链；[模拟器回归](tools/board-regress/README.md)和[实板验收](tools/board-regress/HARDWARE.md)回答不同问题。不要在生产环境做破坏性缓存测试。

工作流覆盖两个正式分支、验证分支及面向正式分支的 PR。集成测试必须使用独立 PostgreSQL 和 JetStream；任务、分析及 Worker 路由测试均要求数据库名以 `acbe_test_` 开头。

在隔离的 Linux 环境指定 `ACBE_TEST_LAYOUT_SDK`、`ACBE_TEST_LAYOUT_CORE`（如 `3.3.13`）和 `ACBE_TEST_LAYOUT_EXPORT`（空目录），运行 `go test ./internal/compiler -run '^Test(PartitionParity|SDKPartitionSwap)$' -count=1 -v`。每个配置检查官方 CLI、标准快速链接、预热和实际分体链接。保留相同变量运行 `node --test internal/web/flash_layout_test.mjs internal/web/esp_write_test.mjs`。见[每周 SDK 验证](.github/workflows/esp-layout-sdk.yml)，缺少工具链或未导出 12 个镜像均失败。升级 Core 时用 `python3 deploy/scripts/esp-layouts.py <3.3.13 平台目录> <4.0.0 平台目录>` 重新生成清单。

**实板数据保留验收**：只用已备份的空白测试板，首次初始化可能格式化文件系统。使用 4 MB S3、`huge_app`，不选整片擦除。网页烧录[验收程序](docs/esp-retention/esp-retention.ino)，用 115200 串口发送 `SEED`（LF 结尾）并记录 `SEEDED` 随机值。只把 `PHASE` 改成 2，重新编译并网页烧录，复位后和断电重启后都必须读到相同的 `RETAINED` 值。再切换 `default` 并取消分区变更，复位复查。分别记录板型、Core、两个任务号和串口输出；模拟串口或编译通过不能代替此验收。

Worker 在每个架构池内共享轮询游标，每个空闲槽最多领取一条消息；空路由不阻塞后续路由。监控 `acbe_delivery_slot_wait_seconds`（已投递至槽位接手）和 `acbe_compile_gate_wait_seconds`（准备完成后等待主机编译额度）。旧版升级时先在低峰执行 [DDL](internal/jobs/migrations/001_phase3a_jobs.sql) 中两条新增 `partition_sha256` 列的语句，再启动 Worker，最后启动 API。

反馈问题时请提供板型、内核、选项、最小复现代码、错误信息，以及首次编译和修改后编译的耗时。请移除源码中的敏感信息。[提交 Issue](https://github.com/ovoVHV/arduino-cloud-build-engine/issues)

## 授权

本项目采用 [CK Arduino Studio 非商用署名源码开放许可协议 v1.0](LICENSE)。保留版权与许可声明，注明项目来源。收费培训、商业平台、硬件套件捆绑等商业场景请先取得书面授权。第三方组件和 Arduino 库各自遵循原许可。

商业授权与合作：QQ `1302600171` · [1302600171@qq.com](mailto:1302600171@qq.com)
