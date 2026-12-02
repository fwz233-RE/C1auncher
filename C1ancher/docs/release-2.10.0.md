# C1ancher 2.10.0

## 统一硬件灰阶直驱底座（免刷机、兼容存量 OTA）

2.10.0 在严格维持 4 组件核心清单（`C1ancher`、`c1pkg`、`C1ancher-launcher`、`c1updater`）及 `MinimumBootstrap=1.0.0` / `MinimumUpdater=1.0.0` 兼容契约的前提下，为同型号存量 C1-Slim 设备新增纯用户态 32 灰阶与动态高刷底座：

- **修复全刷顺序**：`src/hal/linux/display.c` 在请求全刷时先写 `fast_refresh_only=0` 与 `refresh=1`，再写 `/dev/epaper_lcd`，确保退回桌面或外部应用交还后的首帧必走原厂慢速全刷，消除跨模式残影。
- **内建 `C1ancher epd` 单一硬件核心**：通过 `C1ancher epd probe|static|session` 提供只读能力探测、静态 32 灰阶（含 12 脉冲低闪烁清白与局部区域刷）、快速差分黑白 UI 及 30fps 动态灰阶会话（2MB 响应表外置 `C1RESP01` 格式，经 SHA-256 校验后按需 `mmap`）。全核心仅保留唯一一份 `/dev/mem` 硬件层，`C1ancher` 二进制仅增加约 25KB，桌面启动与 `PENDING_BOOT` 确认期完全不触碰 `/dev/mem`。
- **硬件安全与多批次兜底**：接管前强制校验 `app_lease` 独占锁、内核代码段指纹白名单、GPIO 复用/方向寄存器与内核 `disp_proc` 空闲标志（`0x954fa4`），并由 `fork()` 独立看门狗监控心跳与 `POLLHUP`，异常退出时自动关高压（`0x03`）、进深睡（`0x10 0x01`）并重置 `fast_refresh_only=0` / `refresh=1`。未命中白名单的出厂小批次内核自动安全退回原厂黑白通路，可用 `C1ancher epd probe --diag` 采集诊断信息。
- **租约跨子进程透传**：`c1pkg launch` 启动 `direct` 应用时导出 `C1_APP_LEASE_FD`，应用子进程调用 `C1ancher epd --lease-fd` 时通过 inode 与 `flock` 双重验证复用租约，避免自锁。

## 内置中文拼音输入法合入核心与缺陷修复（OTA 自动覆盖全量设备）

2.10.0 将预编译 MIPS 中文输入法服务与 Rime/OpenCC 词库（约 5.5 MiB gzip 压缩包）通过 `.incbin` 直接内嵌进 `C1ancher` 主程序，严格保持 4 组件核心清单（不新增第 5 组件，`C1ancher` 约 7.6 MiB，远低于 32 MiB 单件上限），使存量设备通过标准核心 OTA 即可自动获得中文输入法，并向第三方应用开放调用：

- **免独立包按需解压与零常驻额外内存**：首次启动由子进程校验 SHA-256 并原子解压到 `/storage/c1/ime-runtime/versions/<digest16>/`，自动清理旧版本与中断临时目录，保留既有 `/storage/c1/ime` 用户自学习词库；后续热启动直接走缓存，不触发内嵌 `.rodata` 页换入。新增 `C1ancher ime status|prepare|service` 命令便于诊断与调试。
- **核心缺陷修复**：
  - 修复输入法报错/超时/断连后未清空 `input_view`，导致锁屏文字页永久卡死无法保存的阻塞 bug；首次确认改为安全关闭错误提示，再次确认正常保存。
  - 修复桌面终端触发输入法错误条后无法关闭、终端被锁死在 6 行的问题（再次按 `Shift+Space` 可重试或关闭错误条恢复 8 行终端）。
  - 修复 `c1-ime-service` 崩溃或 `SIGKILL` 后残留 `/run/c1-ime/socket` 且监管器只启动一次、整机重启前无法恢复的问题：服务端改用目录锁 + 非阻塞探测安全清理失效套接字，监管器新增 2s/5s/15s/30s 退避自愈与 `Shift+Space` 立即重试。
  - 修复达到 128 步组字上限（`C1_IME_STATUS_LIMIT`）直接断连丢字的问题，改为可恢复提示（保留当前候选与预编辑，允许选词/退格/取消）。
  - 修复进入锁屏文字/终端或开启中文时未重置键盘层且无层指示的问题：标题栏新增 `[大写]`/`[符号]` 状态提示，进入输入页或开启中文自动回切小写层。
  - 修复终端内 `OK` 键与候选确认、`Ctrl+C` 取消组字及 `Ctrl+P/N/V` 候选高亮失步冲突；短按 `OK` 在组字中确认高亮候选，`OK+键` 继续作为 `Ctrl+键`。
  - 改进自适应候选条宽度（短词让出空间、长词/成语高亮时优先完整展开）、长拼音尾部滚动、无候选时 `Enter` 提交原始 ASCII、以及锁屏文字组字中按 `Back` 先取消拼音而不丢弃草稿。
- **第三方应用接入**：开放纯 Go 客户端（`App/c1device`：`OpenIME()`、`SendEvent()` 等）与纯 C17 客户端（`term-ime/integration/c1_ime_client.*`），接入说明见 `docs/ime-sdk.md`。

## 推荐 OTA 发布顺序

1. **先发 Core 2.10.0**：使用生产私钥执行 `scripts/build-core-release.ps1 -Sequence 31 -Version 2.10.0 -SecurityEpoch 1 -MinimumBootstrap 1.0.0 -MinimumUpdater 1.0.0`，在真机执行 `c1updater prepare-local` 验证升级、确认与回滚后再推线上 `stable`。
2. **再发 App 商店更新**：发布新版 `pic`（旧 Core 下自动无感退回黑白，新 Core 下全屏自动开启 32 灰阶，按 `G` 可切换）；动态视频应用 `c1video` 将响应表作为只读数据随包分发，待响应表许可确认或自研标定完成后上架商店。

## 已完成验证

- 主机回归：`display-test`、`epd-test`、`launcher-partition-cleanup-test`（15/15）及全部 `C1ancher` / `App/c1device` / `App/pic` / `App/c1video` 单测通过。
- 真机验证（`MagicPen-967fa9`，Linux 5.10.186）：
  - `C1ancher epd probe --diag` 命中白名单，旧 Core 2.9.12 返回非零安全降级；
  - 3 次 `SIGKILL` 高压看门狗均自动断电深睡恢复；
  - 5 轮“32 灰阶 ↔ 内核全刷 + 快刷”交替压测零花屏、零超时；
  - `C1ancher epd session` 实测快速黑白 UI 681ms、30 帧动态灰阶 29.8fps（1007ms）、暂停 32 灰阶高清定格 905ms；
  - 纯 Go `c1device` 在旧 Core 下 `SupportsGray32=false`、新 Core 下 `SupportsGray32=true` 且原生/快清渲染通过。
