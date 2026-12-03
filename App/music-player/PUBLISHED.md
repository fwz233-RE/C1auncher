# Music Player 0.3.8 发布记录

2026-12-03 已使用作者 `fwz233` 发布令牌上传至 C1-Slim 正式应用仓库，并从公网重新下载服务端归档完成哈希与内容回验。

- ID：`music-player`；显示名：`Music Player`；作者：`fwz233`
- 版本：`0.3.8`；入口：`music-player`；保留既有启动方式，清单为 `C1PKG-PACKAGE 1`
- 发布及回验时目录序列：`231`
- 服务端归档：`objects/d04a6f166d1ee7ea75f5b46cc8436dc18cc88bb3c79d095810c2f8ba6029b640.tar.gz`
- 服务端包大小：`6,937,387` 字节（较 `0.3.7` 的 `21,159,343` 字节减小 `67.2%`）
- 服务端包 SHA256：`d04a6f166d1ee7ea75f5b46cc8436dc18cc88bb3c79d095810c2f8ba6029b640`
- 本地/服务端 ELF（`payload/music-player`，`3,866,817` 字节）SHA256：`e3430ba9a3335d076a8327b40d16af4e7e937a5c9dc645177d703dce3517797f`

## 0.3.8 变更与验证

- **设备安装包瘦身**：移除随包内嵌的离线源码压缩包（`14.2 MiB`），完整对应源码托管于 GitHub 公开仓库 `fwz233-RE/C1auncher`；打包脚本 `tools/prepare_release.py` 保留可选 `--bundle-source` 参数按需生成离线源码归档。
- **零功能删减与完整许可**：保留 0.3.7 全部功能（C1ancher 2.10.0 硬件 32 灰阶直驱与局部刷新、FLAC 内嵌封面与 `G` 键切换），继续随包提供原样 MiSans Normal 4.003（SHA256 `1a5f4112daaa9473747c6834041646cc9b2c338cb40ab5dbb2f0161f8968ca10`）及官方中英许可文档、`LICENSE`（GPL-3.0-only）与全部 Go / `golang.org/x` 许可声明，共 17 个 payload 文件。
- **验证通过**：Windows 主机 `go test -tags headless` / `go vet -tags headless`、`linux/mipsle` `go vet` 及静态 MIPS32r2 硬浮点 ABI 校验全部通过，公网回下归档与包内 ELF 逐字节一致。

---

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
