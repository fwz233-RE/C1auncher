# Music Player 0.3.7 发布记录

2026-12-02 已使用作者 `fwz233` 发布令牌上传至 C1-Slim 正式应用仓库，并从公网重新下载服务端归档完成哈希与内容回验。

- ID：`music-player`；显示名：`Music Player`；作者：`fwz233`
- 版本：`0.3.7`；入口：`music-player`；保留既有启动方式，清单为 `C1PKG-PACKAGE 1`
- 发布及回验时目录序列：`226`
- 服务端归档：`objects/f89466b4c53a359a66914083b5b526379e2af3f77399765b2e1af3ec67457a54.tar.gz`
- 服务端包大小：`21,159,343` 字节
- 服务端包 SHA256：`f89466b4c53a359a66914083b5b526379e2af3f77399765b2e1af3ec67457a54`
- 本地/服务端 ELF（`payload/music-player`，`3,866,817` 字节）SHA256：`7263df47a36ce2da2ace7c83c96e239fbdaee4120b7b1247d3be7d43f68918b1`
- 对应源码包（`payload/music-player-source-0.3.7.tar.gz`，`14,217,529` 字节）SHA256：`e18869e0d3c9b08741bda503f82a4f0d547a39b5c3864e6d972c0fb8c3f37f8d`

## 0.3.7 变更与验证

- **C1ancher 2.10.0 硬件 32 灰阶直驱与局部刷新**：通过 `c1device.OpenEPDSession` 与新增的 `GrayOptions.Region`（局部区域更新）接入 `C1ancher epd session`；静态模式自动启用真实 32 灰阶渲染专辑封面与定制 32 灰阶黑胶唱盘，进度/音量/状态变更仅局部快刷右侧变化区域而不闪烁或破坏左侧封面；动效模式使用 `DrawFastBW` 差分快刷；在 `2.9.x` 旧核心下自动无感降级为传统黑白刷新。
- **FLAC 内嵌封面支持与 `G` 键切换**：新增 FLAC `METADATA_BLOCK_PICTURE`（block type 6）封面解析并复用 `.cover-cache` 8-bit 灰度缓存；按 `G` 可随时在 32 灰阶与黑白抖动间切换并持久化至 `/storage/c1/music-player/display.json`。
- **主机与真机核验**：`App/c1device` 与 `App/music-player` 全量主机单测与 `linux/mipsle/hardfloat` 交叉 `go vet`/构建通过；已在真机 `MagicPen-967fa9` 上实测 `C1ancher 2.10.0 epd session` 32 灰阶启动、渲染与 `SIGTERM` 干净交还（`EXIT=0`，`VmRSS=13.3 MiB`，零残留进程）。
- **随包完整许可与源码**：原样随包提供 MiSans Normal 4.003（SHA256 `1a5f4112daaa9473747c6834041646cc9b2c338cb40ab5dbb2f0161f8968ca10`）及官方中英许可文档、GPL v3 对应离线可重建源码包及全部 Go 模块许可，共 18 个 payload 文件。
