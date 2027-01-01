# 4C4G 单机实测记录

这份记录汇总了单台 **4 核 4 GiB** Ubuntu 22.04 服务器（`cgroup v2`、`tmpfs`、`bubblewrap`、PostgreSQL、NATS JetStream、本地对象存储，并行编译槽位 `max_compiles=4`）上的几次典型测试数据，方便评估单机大概能撑多大负载。

## ESP32-S3 N16R8：修改 OLED 示例后重编

2027-01-01 在同一线上服务对照主 Worker 版本 `094511e` 与 `191dceb`。使用自写示例和独立测试流量，串行提交。目标为 `esp32:esp32:esp32s3`、Core `3.3.13`、`CDCOnBoot=cdc`、`FlashSize=16M`、`PSRAM=opi`、`PartitionScheme=app3M_fat9M_16MB`。

两组均指定 `no_cache=true`，命中 U8g2 专用动态预编译头和库归档，使用 Split-Link core。按顺序把下面的 Y 坐标设为 11、12、11。每次下载固件，检查长度和 SHA-256；同一位置的两版固件逐字节摘要一致，改变坐标后摘要也发生变化。

| Worker | 第一次 | 第二次 | 第三次 | 编译中位数 |
| --- | ---: | ---: | ---: | ---: |
| 优化前 | 3617 ms | 3932 ms | 3243 ms | 3617 ms |
| 优化后 | 2667 ms | 2302 ms | 2241 ms | 2302 ms |

```cpp
#include <Wire.h>
#include <U8g2lib.h>
U8G2_SH1106_128X64_NONAME_F_HW_I2C oled(U8G2_R0,U8X8_PIN_NONE);
void setup(){oled.begin();oled.clearBuffer();oled.setFont(u8g2_font_6x10_tr);oled.drawStr(1,11,"CK Studio");oled.sendBuffer();}
void loop(){delay(100);}
```

这里的中位数降低约 36%，只反映这组小样本的服务端 `compile_ms`。**不包含预热成本，不能用来推算清空库缓存后的首次编译、其他板型或真机烧录速度。** 不要为复现实验清除生产缓存。

## 先说清楚测试口径

1. **`no_cache=true` 不等于“空白环境全新冷编译”**：
   - `no_cache=true` 关掉的是「相同源码直接复用成品固件」这层缓存，每次请求都会重新走编译、链接、打包和 SHA-256 校验；
   - 但提前准备好的 `core.a`、预编译库 `.a`、PCH 和（开启 Split-Link 时的）底座依然会被复用。
2. **并发脚本的局限**（[`cmd/loadtest/main.go`](../cmd/loadtest/main.go)）：
   - 测试脚本是通过往几种常见模板里塞不同的常量、字符串和延时，批量生成 100 份互不相同的代码去撞服务器，主要用来测排队、内存上限、并发安全和下载校验，不能拿来替代各种真实复杂工程的兼容性测试。
3. **编译耗时 ≠ 用户实际等的时间**：
   - 4 核机器同时最多只跑 4 个编译任务。同时涌进来 100 个请求时，哪怕单个编译只要两三秒，排在后面的人大部分时间还是在等前面的人编完。所以表里同时列了「纯编译」和「含排队的端到端耗时」。

---

## 一、单机 100 并发测试汇总（`max_compiles=4`，`no_cache=true`）

每次测试都是 100 个独立会话同时发 `POST /v1/jobs`，连 SSE 等完成，再下载固件并在客户端重算 SHA-256。

| 测试场景 | 完成数 / 唯一固件 | 全部完成耗时 | 纯编译 P50 / P95 | 端到端（含排队）P50 / P95 / Max | 内存峰值 |
| --- | --- | ---: | ---: | ---: | ---: |
| **v1.1.0 全 9 板极限混沌压测**（`95` 份复杂多库/多文件/25+ 混搭板参 + `5` 份故意语法错，`3.3.13`/`4.0.0` 双内核，含 `N16R8` / `qio120` / `DebugLevel` / `TFT_eSPI` 自定义 `User_Setup.h` / EMO BLE / U8g2 / AsyncWebServer / NimBLE，CPU steal `2.1%`） | `95/95`（95）+ `5/5` 秒报错 | `155.22 s` | `3.15 s` / `19.86 s` | `58.27 s` / `142.15 s` / `152.87 s` | `1.94 GiB` |
| 混合场景 A：50 AVR + 30 C3 + 10 ESP32 + 10 S3（`3.3.13`，开 Split-Link，CPU steal `6.8%`） | `100/100`（100） | `53.94 s` | `1.07 s` / `7.04 s` | `24.49 s` / `52.64 s` / `53.94 s` | `1.66 GiB` |
| 混合场景 B：全部 9 款板 + `3.3.13`/`4.0.0` 双内核重型组合（BLE+OLED、softAP+WebServer、FastLED、TFT_eSPI、AsyncTCP、U8g2+WiFi+JSON、S3 OPI PSRAM） | `98/100`*（98） | `184.53 s` | `3.82 s` / `14.59 s` | `99.41 s` / `174.38 s` / `184.28 s` | `1.91 GiB` |
| 纯 AVR 多库（`Wire+SPI+EEPROM+SoftwareSerial`） | `100/100`（100） | `20.98 s` | `0.69 s` / `1.06 s` | `11.08 s` / `20.11 s` / `20.96 s` | `≤1.25 GiB` |
| 四板混合（标准全量链接：50 AVR + 30 C3 + 10 ESP32 + 10 S3） | `100/100`（100） | `98.90 s` | `2.61 s` / `14.97 s` | P50 `31.26 s`（AVR P50 `19.86 s`） | `1.20 GiB` |
| 全 ESP32-C3（标准全量链接） | `100/100`（100） | `112.33 s` | `4.14 s` / `5.68 s` | `54.73 s` / `108.29 s` / `112.32 s` | `1.20 GiB` |
| 全 ESP32 Classic WiFi+HTTP（开 Split-Link + gzip） | `100/100`（100） | `45.14 s` | `1.56 s` / `2.26 s` | `26.26 s` / `43.60 s` / `45.05 s` | `0.82 GiB` |
| 7 板混合 + 1/3 自定义 `8M/huge_app`（开 Split-Link + gzip） | `100/100`（100） | `40.83 s` | `1.66 s` / `2.42 s` | `17.75 s` / `38.71 s` / `40.68 s` | `0.81 GiB` |
| 7 板 + 81 种随机板卡配置（含首次配置缓存生成） | `100/100`（100） | `96.71 s` | `1.33 s` / `11.26 s` | P50 `54.06 s`（AVR P50 `4.57 s`） | `1.27 GiB` |
| 重型屏幕 + WiFi + JSON + 传感器（`U8g2`/`SSD1306`/`ArduinoJson`/`MQTT`） | `100/100`（100） | `105.38 s` | `4.04 s` / `6.97 s` | `64.51 s` / `100.75 s` / `105.27 s` | `1.37 GiB` |
| 全 9 板混合（宿主机当时 CPU steal 约 `27.9%`） | `100/100`（100） | `171.10 s` | `3.85 s` / `19.76 s` | `76.07 s` / `162.85 s` / `170.81 s` | `2.23 GiB` |
| 100 次相同模板请求（开启固件缓存 + `?wait_ms=500` + gzip） | `100/100`（缓存命中） | `5.85 s` | 缓存命中 | 全部 `< 6 s` | 可用 `≥3.0 GiB` |

> \* 混合场景 B 里有 2 个失败，原因是上游 `FastLED@3.7.8` 库本身还不支持 `ESP32-C5`（编译期 `#error Not yet implemented for unknown ESP32 target`）。其余 98 份全部编过并完成 SHA-256 校验（共下载 `78.97 MB`）；其中 `73/73` 符合条件的 ESP32 任务都走了 Split-Link（`wifi=35`、`ble=28`、`core=10`），剩下 `25` 个走标准快速路径（20 AVR + 5 S3 OPI PSRAM），没有退回 `arduino-cli`。

---

## 二、混合场景 B 各分组纯编译耗时（4 核满载时）

| 分组 | 数量 | 纯编译 P50 | 纯编译 P95 | 路径 |
| --- | :---: | ---: | ---: | --- |
| `AVR Uno / Nano / Mega` | 20 | `0.74 s ~ 1.92 s` | `1.74 s ~ 2.89 s` | 标准快速路径 (`20/20`) |
| `ESP32 3.3.13 FastLED` | 5 | `2.21 s` | `2.66 s` | `Split-Link (core)` |
| `ESP32 3.3.13 TFT_eSPI` | 5 | `2.51 s` | `5.23 s` | `Split-Link (core)` |
| `ESP32 3.3.13 AsyncTCP` | 5 | `3.16 s` | `5.54 s` | `Split-Link (wifi)` |
| `ESP32-S3 4.0.0 WiFi + WebServer` | 5 | `3.71 s` | `7.62 s` | `Split-Link (wifi)` |
| `ESP32 3.3.13 BLE + SSD1306` | 15 | `3.96 s` | `8.25 s` | `Split-Link (ble)` |
| `ESP32 3.3.13 EMO-Bot (softAP + WebServer + OLED)` | 15 | `3.98 s` | `8.94 s` | `Split-Link (wifi)` |
| `ESP32 4.0.0 BLE Server` | 5 | `4.30 s` | `7.84 s` | `Split-Link (ble)` |
| `ESP32-S3 3.3.13 NimBLE + OLED` | 5 | `5.71 s` | `6.62 s` | `Split-Link (ble)` |
| `ESP32-S3 3.3.13 N16R8 OPI PSRAM + CDC` | 5 | `6.63 s` | `8.05 s` | 独立选项缓存 (`5/5`) |

---

## 三、几个典型重型项目的单次对比（空闲单任务，`no_cache=true`）

- **ESP32-S3 N16R8**（`PSRAM=opi + CDCOnBoot=cdc + 16M + app3M`，`3.3.13` & `4.0.0`）：常规冷编 ~`35–36 s` → 动态 Split-Link 温热后 **`0.25 s`**（QEMU 启动验真通过）。
- **ESP32-S3 `4.0.0` `qio120 + 16M + app3M`**：冷编 `36.28 s` → 纯 Go `qio120` 打包 + S3 Split-Link 后 **`0.41 s`**。
- **ESP32-C3 `4.0.0` `CPUFreq=20` + `U8g2` (134 文件) + `BME280`**：整库重编 `49.6 s` → 单文件增量库派生（仅重编 `1/134` `U8x8lib.cpp`）**`4.05 s`**，温热动态 Split-Link **`3.08 s`**（QEMU 启动输出 `F_CPU=40000000`）。
- **ESP32 `3.3.13` 桌面表情机器人（EMO 级）**（`BLEDevice` + `BLEServer` + `Adafruit_SSD1306` + `Adafruit_GFX` + `SPI` + `ArduinoJson`）：标准全量链接 `30.18 s` → 开 Split-Link (`ble`) + 动态组合 PCH 后 **`4.16 s`**。
- **ESP32 `3.3.13` `ESPAsyncWebServer` + `AsyncTCP`**：`14.69 s` → 开 Split-Link (`wifi`) 后 **`6.60 s`**。

## 小结

- 4 核 4G 单机在 4 个并发槽位下能稳稳接住 100 个并发请求，全程没有 OOM、进程残留或 `tmpfs` 泄漏。
- 如果高峰期同时提交的人比较多，想把排队等待时间压下来，靠单机硬拧已经差不多到头了，直接加 Worker 节点共享同一个 PostgreSQL / NATS / S3 最省事。
