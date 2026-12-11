# Benchmarks & Load Test Records

本文档汇总单机 **4C4G**（Ubuntu 22.04，4 核 4 GiB，unified `cgroup v2`，`tmpfs`，`bubblewrap`，PostgreSQL + NATS JetStream + 本地不可变对象存储）上的各阶段实测数据。

## 方法论与口径说明

1. **三层缓存口径**：
   - 压测参数 `no_cache=true` 表示**关闭最终固件产物缓存（Artifact Cache）**，每次请求都重新执行编译、链接、打包与 SHA-256 验签；
   - 预编译核心 `core.a`、预编译库 `.a`、动态 PCH（`.h.gch`）与（在标注 Split-Link 的组中）预链接底座仍然处于预热状态，因此**不等同于空白环境的全新冷编译**。
2. **负载生成器局限**（[`cmd/loadtest/main.go`](../cmd/loadtest/main.go)）：
   - 并发脚本通过在多种模板中注入唯一常量、字符串与延时参数产生 100 份唯一源码与唯一固件 SHA-256，主要用于验证并发调度、队列背压、内存上限、去重、SSE 与下载验签链路，**不能替代大量独立真实工程的兼容性回归测试**。
3. **非同条件横向比较提示**：
   - 下表涵盖不同优化阶段的历史与最新实测（包含宿主机不同 CPU steal 水平），阅读时请同时关注 **纯编译 P50/P95** 与 **端到端等待+编译 P50/P95**。

---

## 一、4C4G 单机 100 并发压测汇总（`max_compiles=4`，`no_cache=true`）

测试链路：100 个独立会话客户端同毫秒发起 `POST /v1/jobs` → 订阅 SSE `GET /v1/jobs/{id}/events` → 下载 `GET /v1/jobs/{id}/firmware` → 客户端重算 SHA-256 并校验固件唯一性。

| 场景 | 成功 / 唯一固件 | 总耗时 / 吞吐 | 纯编译 P50 / P95 | 端到端 P50 / P95 / Max | 峰值内存 |
| --- | --- | ---: | ---: | ---: | ---: |
| **最新 Wave 1**：100 人标准课堂混合（50 AVR + 30 C3 + 10 ESP32 + 10 S3，`3.3.13`，ELF 符号闭包 Split-Link + 动态 PCH，CPU steal `6.8%`） | `100/100`（100） | `53.94 s`（`1.85/s`） | `1.07 s` / `7.04 s` | `24.49 s` / `52.64 s` / `53.94 s` | `1.66 GiB` |
| **最新 Wave 2**：100 人全 9 板双内核（`3.3.13` & `4.0.0`）重型混合（含 BLE+OLED、EMO-Bot softAP+WebServer、FastLED、TFT_eSPI、AsyncTCP、U8g2+WiFi+JSON、S3 N16R8 OPI PSRAM） | `98/100`*（98） | `184.53 s`（`0.53/s`） | `3.82 s` / `14.59 s` | `99.41 s` / `174.38 s` / `184.28 s` | `1.91 GiB` |
| 100 人 AVR 多库（`Wire+SPI+EEPROM+SoftwareSerial`） | `100/100`（100） | `20.98 s`（`4.77/s`） | `0.69 s` / `1.06 s` | `11.08 s` / `20.11 s` / `20.96 s` | `≤1.25 GiB` |
| 100 人四板型混合（标准全量链接基线：50 AVR + 30 C3 + 10 ESP32 + 10 S3） | `100/100`（100） | `98.90 s`（`1.01/s`） | `2.61 s` / `14.97 s` | P50 `31.26 s`（AVR P50 `19.86 s`） | `1.20 GiB` |
| 100 人全 ESP32-C3（标准全量链接基线） | `100/100`（100） | `112.33 s`（`0.89/s`） | `4.14 s` / `5.68 s` | `54.73 s` / `108.29 s` / `112.32 s` | `1.20 GiB` |
| 100 人 ESP32 Classic WiFi+HTTP（Split-Link + gzip） | `100/100`（100） | `45.14 s`（`2.22/s`） | `1.56 s` / `2.26 s` | `26.26 s` / `43.60 s` / `45.05 s` | `0.82 GiB` |
| 100 人 7 板混合 + 1/3 自定义 `8M/huge_app`（Split-Link + gzip） | `100/100`（100） | `40.83 s`（`2.45/s`） | `1.66 s` / `2.42 s` | `17.75 s` / `38.71 s` / `40.68 s` | `0.81 GiB` |
| 100 人 7 板 + 81 种随机多配置（含并发冷物化） | `100/100`（100） | `96.71 s`（`1.03/s`） | `1.33 s` / `11.26 s` | P50 `54.06 s`（AVR P50 `4.57 s`） | `1.27 GiB` |
| 100 人重型屏幕+WiFi+JSON+传感器混合（`U8g2`/`SSD1306`/`ArduinoJson`/`MQTT`） | `100/100`（100） | `105.38 s`（`0.95/s`） | `4.04 s` / `6.97 s` | `64.51 s` / `100.75 s` / `105.27 s` | `1.37 GiB` |
| 100 人全 9 板全混合（含约 `27.9%` 宿主机 CPU steal） | `100/100`（100） | `171.10 s`（`0.58/s`） | `3.85 s` / `19.76 s` | `76.07 s` / `162.85 s` / `170.81 s` | `2.23 GiB` |
| 100 人同模板课堂齐射（开启产物缓存 + `?wait_ms=500` + gzip） | `100/100`（缓存命中） | `5.85 s`（`17.10/s`） | 缓存命中 | 全部 `< 6 s` | 可用 `≥3.0 GiB` |

> \* Wave 2 中 2 例失败均来自上游 `FastLED@3.7.8` 对 `ESP32-C5` 芯片尚无适配而主动触发的 `#error Not yet implemented for unknown ESP32 target`；其余 98 份全部编过并完成端到端 SHA-256 校验（共下载 `78.97 MB`），其中 `73/73` 符合条件的 ESP32 任务全部命中 Split-Link（`split:wifi=35`、`split:ble=28`、`split:core=10`），`25` 份走 `fastpath_full`（20 AVR + 5 S3 N16R8 OPI PSRAM），`0` 次回退 `arduino-cli`。

---

## 二、Wave 2 重型全栈分组明细（4 核满载并发下）

| 场景分组 | 任务数 | 纯编译 P50 | 纯编译 P95 | 命中路径 |
| --- | :---: | ---: | ---: | --- |
| `AVR Uno / Nano / Mega`（Wire/SPI/Servo/DHT/NeoPixel） | 20 | `0.74 s ~ 1.92 s` | `1.74 s ~ 2.89 s` | `Fast-path` (`20/20`) |
| `ESP32 3.3.13 FastLED` | 5 | `2.21 s` | `2.66 s` | `Split-Link (core)` (`5/5`) |
| `ESP32 3.3.13 TFT_eSPI` | 5 | `2.51 s` | `5.23 s` | `Split-Link (core)` (`5/5`) |
| `ESP32 3.3.13 AsyncTCP`（独立引入） | 5 | `3.16 s` | `5.54 s` | ELF 符号闭包自动提权 `Split-Link (wifi)` (`5/5`) |
| `ESP32-S3 4.0.0 WiFi + WebServer` | 5 | `3.71 s` | `7.62 s` | `Split-Link (wifi)` (`5/5`, `4.0.0`) |
| `ESP32 3.3.13 BLE + SSD1306` | 15 | `3.96 s` | `8.25 s` | `Split-Link (ble)` (`15/15`) |
| `ESP32 3.3.13 EMO-Bot (softAP + WebServer + OLED)` | 15 | `3.98 s` | `8.94 s` | `Split-Link (wifi)` (`15/15`) |
| `ESP32 4.0.0 BLE Server` | 5 | `4.30 s` | `7.84 s` | `Split-Link (ble)` (`5/5`, `4.0.0`) |
| `ESP32-S3 3.3.13 NimBLE + OLED` | 5 | `5.71 s` | `6.62 s` | `Split-Link (ble)` (`5/5`) |
| `ESP32-S3 3.3.13 N16R8 OPI PSRAM + CDC` | 5 | `6.63 s` | `8.05 s` | `Fast-path` 独立选项缓存 (`5/5`) |

---

## 三、单次重型真实工程优化对比（保留 `libpthread.a` 后）

在 4C4G 空闲单任务 `no_cache=true` 下实测（验证 `esptool image-info` 结构与校验和合法）：
- **ESP32 `3.3.13` 完整 EMO 桌面机器人**（`BLEDevice` + `BLEServer` + `Preferences` + `Adafruit_SSD1306` + `Adafruit_GFX` + `SPI`）：由标准全量链接 `30.18 s` 优化至 **`6.07 s`**（命中 `Split-Link (ble)`，固件 `1.19 MB`）。
- **ESP32 `3.3.13` `ESPAsyncWebServer` + `AsyncTCP`**：由 `14.69 s` 优化至 **`6.60 s`**（命中 `Split-Link (wifi)`）。

---

## 实测结论

- 在 4C4G 单机 4 个并行编译槽位下，队列背压、优先级防饥饿调度与 `cgroup v2` 资源硬限能够稳定承接 100 人并发突发而无 OOM、无进程或 `tmpfs` 泄漏。
- 唯一源码并发编译场景下，**单次编译时间与用户端到端等待时间是两回事**：并行槽位满载后，后排用户的大部分耗时来自排队等待；要进一步缩短高峰期端到端等待时间，需要通过共享 PostgreSQL / NATS / S3 水平扩展 Worker 节点。
