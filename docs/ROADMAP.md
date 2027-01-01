# 后续计划（TODO / 作者备忘）

记录单机版上线后，接下来准备慢慢补齐的功能和验证项。

## 一、短期随手就能做（不花钱 / 单机可完成）

- [ ] **实体板全覆盖回归**：把剩下的几块板子（ESP32-S2 / C3 / C5 / C6、Uno / Nano / Mega）逐个走一遍「网页编译 → WebSerial 烧录 → 硬件复位 → 串口输出」，尤其是开启 Split-Link 时的 WiFi、BLE、I2C/SPI 屏幕、硬件中断和深度睡眠。
- [x] [Espressif QEMU 预热后回归](../tools/board-regress/README.md) 已支持双内核、同源码标准与分体启动比对，覆盖全局构造顺序、`.data/.bss`、中断与定时器。
- [x] 修复 ESP32-S3 与 ESP32-C6 分体底座启动卡死（根因：`base_stub.cpp` 无条件引用 `analogRead(0)` 触发 `read_cal_channel`；已隔离并经 QEMU 4/4 启动验真，调用 `analogRead` 时自动 fail-closed 回退标准链接）。
- [x] 修正 C5 外部堆注册与 MSPI 初始化顺序，重建 S2 分体底座。两套内核的模拟器验证见[回归说明](../tools/board-regress/README.md)。实板仍按上方清单独立验收。
- [ ] **跟进第三方库适配与用户提交队列**：
  - 定期查看网页「没有想要的库？联系作者兼容」提交进数据库的申请（`library_requests` 表或 `journalctl -u acbe-api -g library-request`），补齐高频缺失库并重新预热缓存。
  - 跟进上游 `FastLED` 新版本对 `ESP32-C5` 的适配情况。
- [ ] **产品体验小功能**：
  - 云端工程保存 / 分享链接，或从 GitHub Gist / 仓库直接导入代码；
  - 常用板卡接线图或示例注释优化。

## 二、中期扩展（按需加板型）

- [x] **新增芯片平台支持**：已接入 RP2040 Pico、STM32F103C8T6、ESP8266 和 UNO R4。具体型号、积木与烧录边界见[板卡与烧录](../README.md#板卡与烧录)。
- [x] [单机 Worker 升级](./SINGLE_NODE_OPERATIONS.md) 已支持双内核运行缓存统一回收、动态底座校验与修复、编译槽位公平调度、启动审计复用、滚动切换和本机只读面板。

## 三、多机横向扩容（等流量大了、真买第二台主机时再做）

单机 4C4G 目前已够日常个人和小班课堂使用；以后真要上多机集群时，按下面 4 项门槛逐一验过再放量（操作步骤见 [`deploy/PHASE3B_ROLLBACK_AND_RUNBOOK.md`](../deploy/PHASE3B_ROLLBACK_AND_RUNBOOK.md)）：

- [ ] **共享持久化对象存储**：把 API 和所有 Worker 节点从本地目录切到共享的 S3 / Cloudflare R2 / OSS / 独立 MinIO。
- [ ] **跨主机固件互通校验**：任意一个 API 副本都能正确验签并下载历史固件和新编固件。
- [ ] **跨主机断网恢复测试**：在真实两台主机之间做断网/丢包注入，确认已接收的任务不丢、不长期卡死在 `queued`，网络恢复后自动完成。
- [ ] **多 API 切换期间 SSE 续连**：切流量或重启单个 API 副本时，浏览器端通过 `Last-Event-ID` 无感重连且不丢编译结果。
- [ ] **分架构 Worker 镜像**：把 AVR / ESP32 RISC-V / ESP32 Xtensa 三类 Worker 分别打成瘦身镜像，按需单独扩某一类池子。

---

## 查看用户提交的库兼容申请（作者自用速查）

线上用户通过网页提交的申请会同时存进 PostgreSQL 的 `library_requests` 表和 `acbe-api` 日志里：

```bash
# 方式 1：查数据库里最近 30 条待处理申请
sudo -u postgres psql -d acbe -c \
  "SELECT id, to_char(created_at, 'MM-DD HH24:MI') AS time, library_name, board_fqbn, core_version, contact, repo_url, notes FROM library_requests ORDER BY id DESC LIMIT 30;"

# 方式 2：直接翻服务日志
journalctl -u acbe-api --no-pager | grep '\[library-request\]' | tail -n 30
```
