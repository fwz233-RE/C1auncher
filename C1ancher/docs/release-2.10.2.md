# C1ancher 2.10.2

## 1. 修复桌面终端中文输入变成 `----`

- **问题根因**：桌面终端在 `child_exec()` 拉起 `/bin/bash --noprofile --norc -i` 时未配置 `IUTF8` termios 标志、UTF-8 locale 及 GNU Readline 8-bit 选项，导致无 UTF-8 locale 的嵌入式设备上 Readline 默认处于 7-bit `convert-meta on` 模式，将 UTF-8 中文多字节输入解析为 Meta 序列并输出 `----`。
- **修复内容**：
  - 打开 PTY 从端后在 `#ifdef IUTF8` 下设置 `tio.c_iflag |= IUTF8`，确保内核行规程正确处理 UTF-8 字节与退格。
  - 仅在 `C.UTF-8`（或回退 `en_US.UTF-8`）经 `setlocale(LC_CTYPE, ...)` 或 `/usr/lib/locale/...` 验证可用时设置 `LANG`/`LC_CTYPE`，避免缺失 locale 时触发 `bash: warning: setlocale` 警告。
  - 在全部三个 `PROMPT_COMMAND` 分支（内嵌空闲检测模块 `image_fd >= 0`、`image_fd < 0` 以及独立构建 `#else` 分支）中，通过 `${C1_TERMINAL_UTF8_READY+x}` 一次性守卫执行 Readline 8-bit 透传配置（`input-meta on`、`output-meta on`、`convert-meta off`、`enable-meta-key off`），不依赖系统是否安装 UTF-8 locale，同时完整保持 `c1_terminal_idle` 自动关机空闲检测契约。
- **测试覆盖**：新增 `tests/test_terminal_utf8.c`（`terminal-utf8-test`），在强制 `LC_ALL=C` 下通过真实 `c1_terminal_start()` 校验 `IUTF8`、`中午中文` UTF-8 回显无 `----`、命令参数透传以及空闲关闭契约。

## 2. 锁屏壁纸支持 32 灰阶（`wallpaper.gray32` / `C1GW01`）

- **格式契约**：与 `App/pic 0.1.6` 逐字节对齐，读取与 `wallpaper.raw` 同目录（`/storage/mtp/Pic/wallpaper.gray32`）的 45,032 字节文件（40 字节头：`C1GW01` 魔数 + `uint16 LE` 版本 `1` + 32 字节 `wallpaper.raw` SHA-256 摘要；44,992 字节 `296 × 152` 行主序 `0..31` 灰阶像素）。
- **严格校验与安全回退**：
  - `src/ui/wallpaper.c` 仅在常规单链接文件、精确 45,032 字节且 EOF、魔数/版本正确、与当前 `wallpaper.raw` 的 SHA-256 一致、且每个像素值均 `<= 31` 时启用 32 灰阶缓存；任何不匹配（例如 MTP 覆盖了 `wallpaper.raw`）或非法文件均静默安全回退到 1-bit `wallpaper.raw`，不删除也不覆盖用户文件。
  - `src/hal/linux/ui_runtime.c` 仅在锁屏壁纸模式且未处于 `PENDING_BOOT` 启动确认期时，通过 `fork/exec` 调用自身 `C1ancher epd static --clear native` 将 44,992 字节写入子进程 `stdin`（带 10 秒超时、持续喂 `c1_liveness_beat()` 心跳和同页同摘要去重）；子进程非零退出或超时自动回退 1-bit 渲染，不阻塞锁屏或休眠。
  - `src/hal/linux/display.c` 新增 `c1_linux_display_invalidate_cache()`，在 32 灰阶锁屏成功后置位 `force_next_full`，确保解锁回到桌面后的第一帧（即使通过快刷接口调用）必定升级为内核慢速全刷以重新同步 `0x24`/`0x26` 平面，彻底消除残影。
- **测试覆盖**：
  - 扩充 `tests/test_wallpaper.c` 覆盖合法 `C1GW01`、MTP 覆盖 `wallpaper.raw` 导致摘要不匹配回退、像素越界（`32`）、魔数/版本/长度错误以及符号链接/硬链接拒绝。
  - 扩充 `tests/test_display.c` 覆盖 `c1_linux_display_invalidate_cache()` 强制下一次快刷升级为全刷、租约跳过不消耗标志及 `reset_cache` 保留标志。
  - 扩充 `tests/test_ui_lifecycle.c` 覆盖 `PENDING_BOOT` 守卫、非壁纸锁屏样式跳过、同页去重、摘要变更重绘、切离锁屏重置以及子进程失败回退 1-bit。
