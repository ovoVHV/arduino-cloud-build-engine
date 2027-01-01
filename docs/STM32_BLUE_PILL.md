# STM32F103C8T6 Blue Pill（实验）

首版仅支持 64 KiB Flash、20 KiB SRAM 的 STM32F103C8T6 Blue Pill，使用 STM32duino 2.12.0、代码模式、串口 ROM 引导程序。默认关闭。已做 Windows 和 Linux 沙箱编译、浏览器模拟串口测试；实板仍需验收。

## 板卡配置

在「配置」中设置硬件串口（xserial）、USB 功能（usb）、编译优化（opt）、调试信息（dbg）和 C 运行库（rtlib）。预设会替换当前的板参组合。USB 功能控制程序运行时的 USB 外设，网页烧录仍使用 USART1，不能通过修改参数切换到 DFU 或改写引导区偏移。

## 实板验收

1. 选一块允许覆盖原程序的测试板，核对丝印和容量。使用桌面 Chrome / Edge 的 HTTPS 或 localhost 页面，在「示例」中打开「Blue Pill 板载灯闪烁 · PC13」。先编译并下载 BIN。
2. 断电接线。使用 **3.3 V 逻辑电平**的 USB-TTL，转换器 TX 接 PA10、RX 接 PA9、GND 接 GND。板子单独可靠供电时不要再接转换器 VCC。不是 RS-232，也不是直接用蓝板的 Micro-USB 刷写。不要连接 5 V 逻辑串口。
3. BOOT0=1、BOOT1=0，上电按 RESET，关闭占用串口的软件。点击「烧录」，选转换器的串口。确认对话框中的设备、型号、页数和起始地址后才能擦除。**将覆盖原程序，也可能覆盖自定义 bootloader。** 不确定就取消。
4. 显示读回校验通过后，BOOT0 拨回 0，按 RESET。确认 PC13 板载灯每秒亮约 250 ms、灭约 750 ms。再做一次断电重启确认。读回相同不等于程序已运行。

手机、仅 WebUSB 或无 Web Serial 的浏览器不做直刷。使用 HTTPS 下载 BIN 后，可用 STM32CubeProgrammer 写到 `0x08000000`。此版本不提供浏览器 ST-Link、DFU、Maple 或偏移应用镜像支持。

## 保护范围

按 ST AN2606、AN3155 使用 USART1，57600 8E1。校验任务目标、固件摘要、地址、格式、内核版本、向量表和长度；识别 ROM 支持的命令、设备 ID `0x0410`、容量寄存器 `0x1FFFF7E0` 和 Flash 可读性。ID 和容量不能唯一确定型号，需人工确认。型号不符、容量读取失败、读保护或无应答时停止，不自动解除保护。

只擦除从页 0 开始、固件覆盖的 1 KiB 页（末页剩余内容也会被擦除），写入后逐字节读回。中断后保持下载模式、检查连线、复位再试；不要假定旧程序仍然完整。

## 独立 Linux 节点

可选：仅在独立 STM32 worker 设置 `ACBE_STM32_PREWARM=true`（或 `-stm32-prewarm`）。通过 SDK 审计后，在接收任务前分别加载默认参数下的空程序和 Wire 预编文件。缺失时用固定示例重建这两套，启动探针应为两次编译留出时间。单槽专用进程使用两个 CLI 编译线程。

要加速切换优化等级后的首次编译，部署前在同一 SDK 安装路径离线生成各档预编文件。使用仅运维进程可写、沙箱不可见的专用目录，不放入 SDK、临时工作区或用户文件目录。无需连接数据库和消息队列，已有的有效文件会跳过。更换 SDK 后重新执行：

```sh
PRESETS=/var/lib/acbe/stm32-presets
acbe-worker-agent -prepare-presets -preset-dir "$PRESETS" -base "$BASE" -pools stm32 -esp32-core-dirs= -require-precompiled=false -fastpath=false -splitlink-mode=off -slots 1 -stm32-prewarm -bwrap -cgroup -tmp /dev/shm/acbe-stm32 -require-tmpfs
ACBE_TEST_STM32_BASE="$BASE" ACBE_TEST_STM32_PRESETS="$PRESETS" go test -count=1 -v -run '^TestBluePillPresetsSandbox$' ./internal/compiler
```

运行时在上述预热开关之外，将 `ACBE_PRESET_DIR`（或 `-preset-dir`）设为同一目录。只常驻默认两套，其余按需读取。按 SDK 审计摘要、安装路径、完整 FQBN 和 Wire 使用情况校验，只复制 SDK 对象和依赖索引到独立沙箱。勾选「重编」仍重新编译草图和链接固件。`-O3` 优先优化固件运行速度，不保证编译更快。损坏或未覆盖的组合不套用其他档位。

多文件预热从各个 `.ino`、`.cpp`、`.c` 及其引用的本地头文件判断是否使用 Wire。若存在 HAL 配置、SDK 同名文件或 SDK 文件名索引不可用，额外源文件和头文件不套用公共预热。CLI 仍检查库依赖、编译选项和平台变更。升级 CLI 后可在独立开发机设置 `ACBE_TEST_BLUEPILL_CLI_BASE` 指向上述 SDK 根目录，运行 `go test -v -count=1 -timeout 15m -run '^TestBluePillMultiFileCLI$' ./internal/compiler`，核对 SDK 对象复用数量及改头文件前后的冷编译 BIN 一致性。此测试直接调用本机 CLI，仅使用固定样例。

CLI 1.4.1 按顺序比对依赖扫描记录。公共预热只在任务私有目录里按源文件顺序调整 `includes.cache` 的草图部分；草图仍实际执行预处理，命令、缺失头文件或搜索路径不符时由 CLI 重新发现依赖。测试同时记录分段耗时、预处理和归档命令次数。Windows 的预构建脚本和 Linux 不同，不要直接据此推算线上耗时。

旧预热包仍可用于多文件工程，保留原编译参数。新包还保存 SDK 的 `objs.a`，并给启动汇编加 `compiler.S.extra_flags=-MMD`，由 GCC 生成真实依赖清单。要省掉重复归档，请使用新版本在新的私有目录执行上述 `-prepare-presets` 和验证，成功后切换 `ACBE_PRESET_DIR`，保留原目录供回退。只复用 core、SrcWrapper 和匹配 Wire 配置的 SDK 归档，不复用草图的 `objs.a`。

增量编译独立开关：STM32 worker 设置 `ACBE_INCREMENTAL=true`（或 `-incremental`），要求 bwrap、已审计的 SDK 和非空任务所有者。按所有者、环境、完整 FQBN、文件名和包含指令隔离。成功后只复用编译对象、归档和依赖索引，记录源码指纹，不保存源码文本或最终固件。改主程序、头文件或 C/C++ 文件时，CLI 在独立目录重建并重新链接；涉及底层依赖变化时可回退完整编译。每项上限 12 MiB，进程内共用 32 MiB LRU，20 分钟不使用后在下次查询时淘汰，重启清空。关闭上述开关并重启即可分别停用。

在独立的干净目录准备已校验的 Linux Arduino CLI（本地验证版本 1.4.1）。不要覆盖现有 AVR 或 ESP32 工具链。以下为预置步骤，联网安装仅在准备阶段进行：

```sh
BASE=/opt/acbe-stm32
mkdir -p "$BASE/bin" "$BASE/data" "$BASE/user/libraries" "$BASE/precompiled-cores/cores"
install -m 0755 "$(command -v arduino-cli)" "$BASE/bin/arduino-cli"
export ARDUINO_DIRECTORIES_DATA="$BASE/data"
export ARDUINO_DIRECTORIES_USER="$BASE/user"
INDEX=https://raw.githubusercontent.com/stm32duino/BoardManagerFiles/main/package_stmicroelectronics_index.json
"$BASE/bin/arduino-cli" core update-index --additional-urls "$INDEX"
"$BASE/bin/arduino-cli" core install STMicroelectronics:stm32@2.12.0 --additional-urls "$INDEX"
```

检查平台、ARM GCC、CMSIS 6.2.0、CMSIS_DSP 1.16.2 及 builtin 工具齐全；同步可信第三方库到 `user/libraries` 并保持工具链只读。只在隔离的 STM32 进程使用空的 `precompiled-cores` 与 `-require-precompiled=false`，走完整 CLI。这不会改变其他池的预编译要求。

```sh
acbe-worker-agent -audit-only -base "$BASE" -pools stm32 -esp32-core-dirs= -require-precompiled=false -fastpath=false -splitlink-mode=off
ACBE_TEST_STM32_BASE="$BASE" go test -count=1 -v -run '^TestBluePill(Incremental)?Sandbox$' ./internal/compiler
```

审计通过后，沿用测试环境的数据库、NATS、存储、tmpfs 和独立监听端口配置，使用同一组参数去掉 `-audit-only`，另加 `-slots 1 -max-compiles 1 -bwrap -cgroup`。确认订阅正常后仅在测试 API 设置 `ACBE_ENABLE_STM32=true` 或 `-stm32`。接口仅接收基础 FQBN `STMicroelectronics:stm32:GenF1`，服务端固定追加 `:pnum=BLUEPILL_F103C8,upload_method=serialMethod`，仅追加受支持的五组板参，不支持自定义目标、标准链接开关或保留文件名 `build_opt.h`、`requiredLibraries.cpp`。

先在隔离环境验证冷编译、缓存命中、固件下载及串口模拟。设置 `STUDIO_TEST_PORT` 为本机测试端口，`CHROME_BIN` 为浏览器路径，安装 playwright-core 后执行 `node internal/web/stm32.browser.mjs`。该测试创建真实的本地编译任务，但串口是模拟的。实板验收前应保留“测试中”标识。回退时先停接 STM32 新任务，再等队列及在途任务清空后停专用节点。
