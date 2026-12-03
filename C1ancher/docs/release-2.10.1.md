# C1ancher 2.10.1

## 内置动态灰阶 EPD 像素响应表（开箱即用，保持 4 组件 OTA）

2.10.1 在 2.10.0 的 32 灰阶与动态高刷 EPD 底座基础上，将 30fps 动态灰阶所需的 `C1RESP01` 像素物理响应表（原始 2.0 MiB，确定性 gzip 压缩后约 462 KiB）直接内嵌进 `C1ancher` 主程序，严格维持原有 4 组件核心清单（`C1ancher`、`c1pkg`、`C1ancher-launcher`、`c1updater`）及 `MinimumBootstrap=1.0.0` / `MinimumUpdater=1.0.0` 兼容契约，存量 2.10.0 设备可直接通过无线 OTA 无感升级：

- **统一硬件标定分发**：响应表源资产 `src/epd/pixel_response.bin.gz` 在构建期经 `scripts/pack-epd-response-bundle.py` 校验 `C1RESP01` 头与载荷 SHA-256，通过 `.incbin` 嵌入 `.rodata`，`C1ancher` 总大小约 7.7 MiB（远低于 32 MiB 单件上限）。
- **零常驻内存与启动预置**：桌面主循环首帧绘制后自动调用 `c1_epd_response_prepare()`，首次启动将响应表经 `/bin/gzip -dc` 解压、完整 2 MiB SHA-256 校验后原子发布至共享路径 `/storage/c1/share/c1epd/pixel_response.bin`；后续热启动仅校验文件元信息与 48 字节头部（真机实测约 0.01s），不触发内嵌 `.rodata` 页换入。
- **既有应用免改即享高刷**：已上架商店的 `Bad Apple 0.1.2`、`CardenzaSynth 0.3.0` 与新上架的 `C1 Video 0.1.0` 升级核心后无需自带 2 MiB 响应表副本，自动识别 `/storage/c1/share/c1epd/pixel_response.bin` 启用 30fps 动态灰阶模式。
- **CLI 与自愈增强**：
  - 新增 `C1ancher epd prepare [--path PATH] [--verify]` 用于手动预置、校验或修复响应表；
  - `C1ancher epd probe --diag` 新增 `resp_embedded=1` 诊断字段；
  - `C1ancher epd session` 在未显式传入 `--response-table` 时，会在收到动态会话请求时按需准备并加载内置响应表（静态灰阶/黑白会话零额外开销）；若共享路径下的响应表被误删或内容损坏，会话自动触发重建修复。

## 同步配套应用更新

- **`C1 Video`（`c1video 0.1.0`）**：正式上架应用商店，默认使用核心提供的 `/storage/c1/share/c1epd/pixel_response.bin`，播放 `/storage/mtp/Video` 与 `/storage/c1-video` 下的 `.c1v` 动态灰阶视频。
- **`Picture Viewer`（`pic 0.1.5`）**：发布 32 灰阶 EPD 全屏渲染与旧核心自动回退黑白支持。
