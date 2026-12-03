# Arduino Cloud Build Engine

面向 **Arduino C/C++** 生态（首批核心支持 **AVR + ESP32 / ESP32-S3 / ESP32-C3**）的云端分布式固件构建引擎。

## 仓库目录规划

- [`phase2-baseline/`](./phase2-baseline/) — **Phase-2 冻结基线**（只读基线版本）：包含实机跑通 1,000 份独立 AVR + 125 份独立 ESP32 WiFi+HTTP 零缓存压测的 Go v2 服务端源码、压测校验工具、AVR/ESP32 优化构建配置（`platform.local.txt` / `ld_flags_nocref` / `precompiled=full` / `Arduino.h.gch`）、一键环境复现脚本、SHA-256 冻结清单与完整实测报告。
- **Phase-3A（开发中）**：基于 Phase-2 已验证的编译内核，推进 BoM v3（逐文件可审计清单）、PostgreSQL + NATS JetStream 分布式控制面、AVR / Xtensa / RISC-V 独立瘦身 Worker 池、崩溃自动恢复与 S3/OSS/COS/R2 固件分发层。

## 快速入口

- 查看冻结基线说明与编译运行方式：[`phase2-baseline/README.md`](./phase2-baseline/README.md)
- 查看 Go 云编译服务端 v2 源码：[`phase2-baseline/cmd/cloud-compiler/main.go`](./phase2-baseline/cmd/cloud-compiler/main.go)
- 查看高并发压测校验工具源码：[`phase2-baseline/cmd/loadtest/main.go`](./phase2-baseline/cmd/loadtest/main.go)
- 查看 Phase-2 实机验证报告：[`phase2-baseline/docs/phase2_validation_report.md`](./phase2-baseline/docs/phase2_validation_report.md)
