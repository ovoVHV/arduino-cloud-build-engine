# 单机 Worker 运维与验收

适用范围为 Linux、systemd、本机 PostgreSQL 和 JetStream、AVR 与两套 ESP32 内核。以下脚本假定三个池共用一个 Worker，按进程限制编译并发。多进程时需分别分配额度。

## 从哪里看

线上管理员可直接打开 [运维后台](https://goodicc.shop/ops/)，用独立运维账号登录。服务器仍只在回环接口监听 9092。HTTPS 入口由 Caddy 验证密码，验证通过后只转发到只读首页，移除登录头、站点 Cookie 和代理身份头。请使用可信浏览器，公共设备上建议用隐私窗口并在使用后关闭整个窗口。

新部署可参考 [Caddy 配置示例](../deploy/caddy/ops.example.caddy)。通过 Caddy 服务环境提供 `ACBE_OPS_USER` 与 `ACBE_OPS_BCRYPT`，用 `caddy hash-password --algorithm bcrypt` 从标准输入生成散列。仅在 HTTPS 站点导入，勿将此入口放入兼容明文 HTTP 的共用配置。部署后检查未登录返回 401、登录成功返回 200、跨站嵌入返回 403，且响应禁止缓存。

- `/healthz` 表示进程存活。`/readyz` 还检查 PostgreSQL、NATS 和已就绪池数。池完成所有关联内核的环境审计、环境清单发布和持久消费者初始化后才开始领取任务。未全部就绪时返回 503。
- 设置 `ACBE_OPS_ADDR=127.0.0.1:9092` 后，登录主机的用户可读取只读面板。默认不开启。不要将端口转发到公网或接入反向代理。面板没有独立用户认证，要求主机本地账户可信。
- 在管理电脑上用 `ssh -N -L 127.0.0.1:19092:127.0.0.1:9092 user@worker-host`，保留会话，打开 <http://127.0.0.1:19092/>。关闭 SSH 即可断开转发。
- 数据库提供近 24 小时构建概况、成功任务排队和端到端 P95，以及 10 分钟内提交过任务的身份数。该人数不代表在线设备数。当前 Worker 保留最近 512 次处理的统计和 32 条耗时明细，重启清空。失败分类可能包含缺失头文件名。面板不显示源码、完整编译日志、身份 ID 或访问令牌。队列等待和进程内等待编译槽位分开显示。
- 排查缓存请看 Worker 的 `acbe_runtime_disk_percent`、`acbe_runtime_cache_bytes` 和 `acbe_runtime_cache_reclaimed_bytes_total`。按最近一次扫描前数据展示用量，回收值按逻辑文件大小累加。与 `df` 实际释放的文件系统块数可能有差异。

## 调度与编译

`-slots` 是每个架构池的消费者数，`-max-compiles` 是当前进程三个池共享的前台编译上限。已命中的产物仍需校验，跳过编译槽位。竞争槽位时先照顾占用较少的用户，再参考板型、参数、库和近期编译时间。等待 15 秒以上的请求按先后顺序优先。该策略只作用于本进程已经领取的工作，耗时预测会随重启重置。

离线准备脚本和 Worker 共用 `internal/compiler/templates/*.cpp.tmpl`。单独复制脚本时请同时复制模板并指定 `ACBE_SPLIT_TEMPLATES`。模板摘要和环境摘要参与动态配置键。读取动态 Split-Link 底座时校验五个文件，包括链接脚本、符号表和分段数据。缺失或校验失败时改用标准链接，符合条件时后台隔离旧目录并重建。旧的静态底座允许缺少新校验清单，仍执行原有环境和分段校验，不自动覆盖静态工具链。后台预热等待空闲最多 10 秒，繁忙时留待下一次请求触发。ESP32-S2 只有在重建底座并通过启动比对后才应加入白名单。详见 [S2 与 C5 回归](../tools/board-regress/README.md)。

## 缓存策略

升级前备份统计表，先执行 [005_build_stages.sql](../internal/jobs/migrations/005_build_stages.sql) 或让新版 API 自动迁移，再切换写入统计的 Worker。新增列可空，回滚二进制无需删列。运营端资源随主 Worker 打包，不是公共编辑器的静态资源。

1. 在隔离 SDK 准备 U8g2、FastLED，执行 `bash deploy/scripts/stage-lvgl.sh "$STAGING/user/libraries/lvgl"`。脚本验证 Arduino 索引中 8.4.0 的 SHA-256，保留许可证，并把默认配置的相对引用收进受审计的库目录；目标必须不存在。不要直接修改运行中的库文件。
2. 在包含 AVR 与默认 ESP32 内核的主 Worker 上沿用正式的沙箱和 SDK 映射，追加 `-prepare-libraries -runtime-gc=report`。离线模式不连接队列，缺库或不兼容会报告错误。ESP32 3.3.13 对应 11 个组合。再次执行检查 `archive_hit=true`；它只代表归档命中，不等于整包命中。FastLED 3.7.8 的 ESP32 预热仅对 3.3.13 开启。
3. 隔离环境设置 `ACBE_TEST_HEAVY_ESP`、`ACBE_TEST_HEAVY_AVR` 指向对应 SDK，运行 `go test -count=1 -timeout=12m -v -run '^TestPreparedLibraries$' ./internal/compiler`。使用新的自定义配置缓存目录，检查默认库命中、32 位色深配置单独构建、修改草图后命中自定义配置及切回默认配置。
4. 启用 `ACBE_WARM_PRESETS=true` 后，主进程在至少两个槽位、没有前台任务且磁盘允许时，每分钟最多检查一个组合，每项约六小时刷新一次。后台失败只延后重试，不影响接单。预热用独立低优先级沙箱，不读取客户工程。

在磁盘使用率 75% 至不足 85% 且未超过预算时，普通库最近 24 小时的保留上限为 256 MiB 与总预算 1/16 的较小值。重建至少 4 秒、至少 32 个单元、大归档及已知重库最后回收，最近七天保留上限为 384 MiB 与预算 1/10 的较小值，两档针对同一批库计算，不叠加。四款目标板的 U8g2 核心 PCH 另保留八小时，最多 1 GiB 或预算 1/5，取较小值。总预算、PCH 限额和高磁盘压力优先。

生产环境采用标准链接。可安装 [systemd 覆盖配置](../deploy/systemd/acbe-worker.service.d/90-resource-first.conf) 清除旧环境变量的分体链接白名单；同时检查启动参数中没有显式启用 `-splitlink` 或 `-splitlink-mode=on/allowlist`。重启后检查启动日志 `fastpath=true splitlink=off`。普通预热快照以 `.seed.standard` 结尾，不含分体底包，库和 PCH 仍可预热。用隔离 SDK 执行 `go test ./internal/compiler -run '^TestC3ResourceParity$' -count=1 -v`，要求预热后默认与增量固件均与标准对照相同，且重复编译命中增量缓存。

在主 Worker 的默认 ESP32 SDK 中安装 U8g2 后，可用 `-prepare-presets -preset-dir "$PRESETS" -runtime-gc report` 离线预建。需沿用正式服务的 SDK 映射、板卡挂载和沙箱配置。命令不领取线上任务。确认日志出现 `prebuilt preset s3_n16r8/u8g2`，私有目录出现 `*.seed.libs.u8g2`。未安装该库的 SDK 仍只处理原有固定预设。

离线预建仍针对默认 SDK。在线启用 `ACBE_WARM_PRESETS=true` 后，每套已配置的 ESP32 Core 会错峰刷新 S3 N16R8 和 C3 SuperMini；非默认 SDK 的固定示例不依赖 NeoPixel 或 U8g2。所有版本共享同一个空闲槽，受白名单、环境审计、前台负载和 85% 磁盘压力限制。按版本查找 `preset s3_n16r8 core=... ready` 及 `preset c3_supermini core=... ready`；快照按 SDK 路径和环境摘要隔离。

设置 `ACBE_WARM_PRESETS=true` 和 `ACBE_PRESET_DIR` 后，主进程空闲时会刷新预设。OLED 只持久化库归档和元数据，不将大型 PCH 复制到快照。进程重启会清空兼容性分析结果，空闲试编可以提前填充。使用只读目录或遇到磁盘压力时，应先检查可用空间和服务账户权限，不要删除运行中的 SDK。

同一构建有时会产生不同的二进制，例如动态底座首次预热前后。对象内容冲突时，Worker 单独存放新产物，保留校验通过的旧索引。如果另一任务抢先提交了不同产物，当前任务带原租约再次提交，只关联自己的产物，不改索引或写入自愈事件。`acbe_artifact_index_preserved_total` 统计保留索引的交付。

`ACBE_RUNTIME_GC` 默认 `off`，保留原有局部回收。`report` 只预估统一回收，`apply` 执行统一回收。两个模式都接管原来 PCH 和自定义库的局部回收。建议先以 `report` 核对日志。`ACBE_RUNTIME_BUDGET_MB` 默认 6144 MiB，跨内核合计。每个根目录还遵循 `ACBE_MAX_PCH_CACHE_MB` 和自定义库的 256 MiB 限额。

只扫描 `precompiled-cores/fastpath-runtime/{pch,libs,override-libs,profiles}` 内具有匹配名称和元数据的普通缓存目录。动态底座随所属配置一起回收。工具链、离线底座、数据库、源码、固件和 BoM 均在策略范围外。原有固件保留策略独立运行。

| 文件系统使用率 | 最短保护期 | 每轮字节上限 | 后台预热 |
| --- | --- | --- | --- |
| 低于 75% | 60 分钟 | 512 MiB，仅超出预算时 | 空闲时 |
| 75% 起 | 60 分钟 | 512 MiB | 空闲时 |
| 85% 起 | 30 分钟 | 1 GiB | 暂停 |
| 90% 起 | 15 分钟 | 2 GiB | 暂停 |

按最近修改或访问标记排序，每轮最多 96 个目录。达到 75% 后目标为 74%。默认两个根目录在同一磁盘。使用率按非保留空间计算并向下取整。启动约 10 秒后首次检查，其后每 5 分钟一次。编译和预热持共享锁，回收无法取得排他锁时跳过，30 秒后重试。预算属于软限额，持续繁忙、单目录超过单轮上限或磁盘被其他文件占满时需要人工排查。不要让不支持目录锁的旧 Worker 与自动回收长期并行。

## 审计、更新与回滚

- 默认按两个并发执行环境审计。可用 `ACBE_AUDIT_PARALLEL` 调节，范围 1 到 4。在服务的同一环境下运行 `acbe-worker-agent -audit-only` 可单独检查工具链。
- 可设置 `ACBE_AUDIT_CACHE_DIR` 为 Worker 所有、权限 0700 的本地绝对目录。只适用于受信任、只读的 SDK。Linux 在同一开机周期内按设备、inode、ctime、mtime 和大小复用摘要，24 小时到期。4 KiB 以下及刚变化的文件重新读取。重启不续期。清空该环境变量可强制下次启动从文件重算。索引完整性校验不能抵御有主机写权限的攻击者。
- 从已验证的干净提交构建 `go build -trimpath -o /root/worker-next ./cmd/worker-agent`。先确认环境文件是 `/etc/acbe/env`，服务是 `acbe-worker`，二进制是 `/usr/local/bin/acbe-worker-agent`，数据库是本机 `acbe`，API 和 Worker 分别在 8088 和 9091。核对脚本内的端口、路径和缓存策略后，空闲时运行 `bash deploy/scripts/roll-worker.sh /root/worker-next`。
- 该脚本显式启用自动回收和本机面板。保留旧二进制和配置，预审计后用 19093 端口的临时单槽 Worker 接力。切换时会短暂增加一个编译槽位，须留出内存余量。新进程通过就绪和面板检查后，接力进程停止接单，在途编译最多继续 60 秒。后续任务仍由租约恢复机制兜底。API 无需重启。
- 激活检查失败时脚本尝试恢复旧版。需要事后回滚时，在空闲时停 Worker，将脚本记录的备份目录中 `previous` 恢复到原二进制路径，将 `previous.conf` 恢复到 `/etc/systemd/system/acbe-worker.service.d/60-local-operations.conf`。如果备份没有配置文件，移除此脚本创建的同名配置。执行 `systemctl daemon-reload` 和 `systemctl start acbe-worker`。检查日志、存活、各架构实际编译及固件 SHA-256。旧版可能只有存活探针。已回收的临时缓存按需重新生成。

## 旧发布文件冷归档

只对逐项确认不用的历史 API / Worker 二进制操作。先排除当前版本、近期回退包、服务和脚本引用的文件。不要输入 SDK、缓存、工程、配置或目录。以 root 运行，确保 PATH 包含 Go、zstd、fuser 和 PostgreSQL 客户端。示例中 `old` 为待归档文件的绝对路径：

```bash
script=deploy/scripts/archive-cold-releases.sh
bash "$script" "$old"
nice -n 15 ionice -c3 bash "$script" --apply "$old"
bash "$script" --restore "$old".*.zst
```

默认只列候选项。写入时要求本机 acbe 库无排队、在途和近 5 分钟任务，1 分钟负载低于 2.5。仅接受指定路径格式、修改超过 8 小时、root 所有、无链接、权限 700 或 755 的发布程序。逐份单线程压缩，解压比较和 SHA-256 校验通过后才移除原文件。中断时若两份并存，保留原件，先人工核对。归档名记录权限和原文件摘要，勿改名。还原校验后在原路径创建文件，保留压缩包，不覆盖已有文件，不会自动切换服务。此操作不能代替异机备份。

## 清单性能回归

在独立工作树设置 `ACBE_BENCH_SDK` 为已准备的 SDK 根目录，`ACBE_BENCH_FQBN` 为基础板型（默认 ESP32-S3），运行 `go test -run '^$' -bench '^BenchmarkWorkerManifest$' -benchmem -benchtime=6x -count=3 ./internal/worker`。Drift 逐项检查环境，New 按不同源码发布两份清单，Hit 核验已有的两份清单。使用临时存储，不接入生产队列。结果不是完整编译耗时，B/op 是累计分配字节数，不是常驻内存。

## 启用 Leonardo 和 Micro

两款板共用 AVR 池，默认关闭。使用 AVR 1.8.8，各自生成独立的核心、引脚定义和编译配置。仅支持代码模式。桌面 Chrome / Edge 可通过 Web Serial 测试官方 Caterina（AVR109）烧录，其他环境保留 HEX 下载。不要走 Uno 的网页烧录流程。

1. 在未接入生产流量的完整 SDK 中，使用该 SDK 最终的绝对路径执行 `BASE=/path/to/staged-sdk bash deploy/scripts/prepare-fastpath.sh avr_leonardo,avr_micro`。生成的配置含绝对路径，不可搬移。新建空白环境用 `avr` 准备全部五款 AVR。不要在运行中的 Worker 上改动受审计的 SDK。
2. 在独立环境执行 `ACBE_TEST_AVR_MATRIX_BASE=/path/to/staged-sdk go test -count=1 -v -run '^TestAVRMatrixCLI$' ./internal/compiler`，确认五款 HEX 均与 CLI 对齐。在新 Worker 的服务配置中设置 `ACBE_ENABLE_AVR32U4=true`，使用新 SDK 执行 `-audit-only`。检查 AVR、ESP32 两套内核的审计结果。独立 STM32 Worker 和预热目录按 [Blue Pill 运维说明](STM32_BLUE_PILL.md) 更新，不使用三池滚动脚本。
3. 只在低峰、排队和在途任务均为零时切换。先备份可执行文件、服务配置和原 SDK 路径，保持 API 新板开关关闭。新 Worker 全部就绪且旧 Worker 停止接单后，再对 API 设置 `ACBE_ENABLE_AVR32U4=true` 并更新携带新版 IDE 的 API。若共用环境文件，分阶段使用独立服务配置，避免 API 提前接单。
4. 用带测试流量标记的会话检查 `GET /v1/boards`：默认不出现这两块板，新页面附带兼容头 `X-ACBE-AVR32U4: download` 时应出现两块。分别提交包含自建头文件、两个 C++ 文件和 Wire 的工程，修改头文件再编译并检查 HEX 发生变化。实板验收时单独接入目标板，确认 1200 波特率复位、首次授权新串口、写入、读回及重启后实际运行，另测按 RESET 手动选取启动串口。检查原有板卡和两个服务的就绪状态。
5. 回退时先在 API 关闭新板开关，再等待排队和在途任务全部结束，最后恢复 Worker、原 SDK 和配置。已经保存的新板工程应可编辑、导出，不应被自动转换为其他板型。

## 验证

`go vet ./...`、`go test -count=1 ./...` 和 `go test -race ./internal/compiler/... ./internal/bom ./internal/worker ./internal/ops ./internal/queue ./internal/metrics`。真实数据库和 JetStream 测试只使用独立的临时服务。固件测试参考 [QEMU 与实板回归](../tools/board-regress/README.md)。损坏注入只能在隔离缓存树执行。QEMU 无法代替实板外设和 USB 验证。
