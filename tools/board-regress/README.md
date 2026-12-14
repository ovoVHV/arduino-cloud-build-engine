# Split-Link 启动回归与实板工具

## 服务器预热后检查

准备好 Linux 编译环境、Go、Python 3.10+、bwrap、/dev/shm，以及 [Espressif QEMU](https://docs.espressif.com/projects/esp-idf/en/stable/esp32s3/api-guides/tools/qemu.html)。使用乐鑫发行版携带的 ROM，将两个 bin 目录加入 PATH。通过 `qemu-system-xtensa -machine help` 和 `qemu-system-riscv32 -machine help` 检查机器名。通用系统 QEMU 可能缺少这些机器。

从仓库根目录运行，输出目录必须是新目录。默认 3.3.13 位于 `/opt/arduino-cloud-bench-esp32-3.3.13`，4.0.0 和 AVR 位于 `/opt/arduino-cloud-bench`。可传绝对路径 `--base3` 和 `--base4` 覆盖。每个 ESP32 环境只应有指定的一个内核。

```bash
# 发布门槛示例，覆盖两套内核
bash deploy/scripts/check-split-link.sh --out /tmp/ck-gate --boards esp32 esp32c3 esp32c5
# 完整矩阵，包含待排查的 S3 和 C6。失败会返回非零
bash deploy/scripts/check-split-link.sh --out /tmp/ck-all
```

- 调用与 Worker 共用的 Runner，一次编译一个固件，跳过 API、队列与产物缓存。仅对工具内置的可信探针使用。工具独立开启待测板型的分体链接，不修改生产白名单。不可将编译辅助程序暴露为用户接口。
- 每对源码一致，强制标准和允许分体分别编译。实际回退、非完整镜像、固件长度或 SHA-256 不符都失败。每次冷启动将合并镜像从地址 0 写入全新的 4 MiB 模拟 Flash，余下字节填 0xff。
- 每次启动独立核对探针值，同时比较两次的有序标记及去掉时间戳的 SDK E/W 诊断。默认限时 20 秒，终止标记后多观察 750 毫秒。启动崩溃、空日志、重启、超时和错误值均不通过。原始 UART、QEMU 和构建日志分目录保存。结果见 `results.json`。相同 SDK 诊断仍需人工复核。
- 该工具验证基础 core 底座的启动和探针行为。WiFi、BLE、ADC、外设时序、断电和实际串口烧录需独立验证。不能把一次通过扩展成对全部程序或底座的保证。
- 发布前在独立环境重建底座。旧版底座不会因源码更新自动改变。仅把两个内核都通过的板型加入 Worker 的 `ACBE_SPLIT_LINK_MODE=allowlist` 和逗号分隔的 `ACBE_SPLIT_LINK_BOARDS`（完整基础 FQBN），无通过项时设置为 `off`。更新底座需排空并重启 Worker，重新审计环境清单。回滚时优先切 `off`，避免恢复已发现冲突的底座。

## 实板包

```bash
go build -o /tmp/ck-probe-build ./tools/board-regress
python3 -B tools/board-regress/regress.py kit --builder /tmp/ck-probe-build --out /tmp/ck-hil
python3 -B -m unittest discover -s tools/board-regress
python3 -m zipfile -e /tmp/ck-hil/board-kit.zip /tmp/ck-hil/ui
node tools/board-regress/test_kit.mjs /tmp/ck-hil/ui
```

只用本次自行生成的可信包做 Node 测试。该测试执行包内脚本，用项目的实际导入函数及合成日志检查完整 28 项。每个实板工程必须先通过独立编译才会生成 ZIP。解压后按 [操作说明](HARDWARE.md) 打开 index.html，浏览器不会自动烧录。编译结果 COMPILED 与实板结果分别记录。

## 2026-12-14 双内核增补验证

3.3.13 的旧 S2 core 底座同时带有 `rmt_driver_install` 和 `rmt_new_tx_channel`，在进入 setup 之前因 RMT 冲突反复重启。用当前共用模板重建 core 和 WiFi 底座。使用 [Wokwi 自定义固件启动](https://docs.wokwi.com/guides/esp32#custom-application-firmware) 对照相同测试程序。两套内核的标准和分体镜像均通过 8 个启动标记检查。WiFi 连接和其他外设仍待实板验证。

C5 的 ESP-IDF 启动钩子在 Arduino 把外部内存注册到堆之前尝试分配屏障缓存行。针对当前两套 SDK，链接层在外部堆可用后立即调用原有 MSPI 初始化函数。保留 SDK 原始分配和诊断，硬件缺失时不伪造可用内存。QEMU 重测标准和分体共 4 次，无原分配错误。Wokwi C5 设为 4 MiB quad PSRAM，显式启用 PSRAM 后两套内核均注册 4194304 字节并通过 4096 个 32 位字的写入回读。此项使用标准链接，不覆盖全部容量或实际硅片时序。

在独立测试目录中按内核生成资源。`BASE` 必须为准备好静态 Fast-Path 的绝对路径，`DIR` 为新的版本目录，`V` 分别为 3 和 4。SDK 版本变化时需要重新评估 C5 适配，脚本会拒绝未知 IDF 版本。

```bash
mkdir -p "$DIR/$V"
bash deploy/scripts/c5/prepare.sh "$BASE" "$DIR/$V/esp32c5"
bash deploy/scripts/prepare-s2.sh "$BASE" "$DIR/$V/esp32s2"
cc -Wall -Werror deploy/scripts/c5/test_order.c -o /tmp/acbe-test-order
/tmp/acbe-test-order
```

在私有挂载命名空间将新目录的 `split` 绑定到各板型原有的 `precompiled-cores/fastpath/<chip>/split`，将 C5 的 `flags` 绑定到对应 SDK 的 `flags` 子目录。在此环境中运行以下检查。`verify` 之前，需在相应的模拟机上手动运行每个 `fw.bin` 并将完整启动串口文本放在同目录的 `uart.log`。只上传公开探针，切勿上传用户工程。

```bash
go build -o /tmp/board-check ./tools/board-regress
python3 tools/board-regress/regress.py qemu --boards esp32c5 --builder /tmp/board-check --out /tmp/c5-qemu
for board in esp32s2 esp32c5; do
  python3 tools/board-regress/extra_boot.py build --board "$board" --builder /tmp/board-check --out "/tmp/check-$board"
done
# After capturing UART logs
for board in esp32s2 esp32c5; do
  python3 tools/board-regress/extra_boot.py verify --board "$board" --out "/tmp/check-$board"
done
```

上线时使用 root 持有、其他用户不可写的 `/opt/acbe-board-layers/<release>` 目录。将已通过验证的完整白名单写入该目录的 `qualified.env`，只含一行 `ACBE_SPLIT_LINK_BOARDS=...`。将版本目录作为 `roll-worker.sh` 的第二参数，脚本会验证文件摘要，在预检、临时接力 Worker 和正式 Worker 中使用相同的只读挂载。不要在线覆盖已挂载的目录。若需回滚，同时恢复上个版本的 `70-board-layer.conf`，首次部署时移除该文件并重载 systemd。原厂 SDK 文件保持原样。

## 2026-12-13 首轮结果

使用 [乐鑫 9.2.2 构建](https://github.com/espressif/qemu/releases/tag/esp-develop-9.2.2-20261109)，Arduino-ESP32 3.3.13 和 4.0.0 各跑一次标准和分体。表内计数分母为内核数。

| 板型 | 标准启动 | 分体启动 | 备注 |
| --- | --- | --- | --- |
| ESP32 | 2/2 | 2/2 | 3.3.13 重建前发生 RMT 冲突 |
| ESP32-C3 | 2/2 | 2/2 | 3.3.13 重建前发生 RMT 冲突 |
| ESP32-C5 | 2/2 | 2/2 | 同上，两种模式均报告 PSRAM memory barrier 的 dummy cacheline 分配失败，未验证 PSRAM |
| ESP32-S3 | 2/2 | 0/2 | 分体启动超时，保留标准链接 |
| ESP32-C6 | 2/2 | 0/2 | 分体启动超时，保留标准链接 |
| ESP32-S2 | 未模拟 | 未模拟 | 该版本没有对应机器，保留标准链接 |
| Uno、Nano 新旧引导、Mega 2560 | 未模拟 | 不适用 | 仅编译检查 |

S3、C6 在 4.0.0 的模拟器抽样时，程序计数器停在 `read_cal_channel` 附近。该线索不足以判断真实芯片的表现。所有实板项目仍待实测。
