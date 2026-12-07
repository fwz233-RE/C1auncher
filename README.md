# C1auncher：C1-Slim 设备端与应用开发

这里集中维护 C1-Slim / MP-D261 的设备端核心和普通应用源码，目的是让开发者能阅读实现、编译自己的程序，并通过发布工具把应用上传到现有软件仓库。

## 下载与安装

**当前设备核心版本为 2.10.3（更新序列 34）**，内建纯用户态 **32 灰阶与动态高刷 EPD 直驱底座（含内置 30fps 动态像素响应表与 32 灰阶待机壁纸）**、**内置中文拼音输入法（Rime + OpenCC 预编译词库）**，并在设置中支持关闭「联网获取内容」以显示默认桌面标语，详见 [2.10.3 版本说明](C1ancher/docs/release-2.10.3.md)、[2.10.2 版本说明](C1ancher/docs/release-2.10.2.md) 与 [2.10.0 版本说明](C1ancher/docs/release-2.10.0.md)。

> **重要提示（旧版用户升级必读）**：已升级至 `2.10.0` / `2.10.1` / `2.10.2` 的设备可直接通过无线 OTA 升级至 `2.10.3`。因早期核心签名私钥已遗失，更早版本设备（`2.9.12` 及以前）无法直接无线 OTA，请先前往最新的 [C1ancher 2.10.2 Release](https://github.com/fwz233-RE/C1auncher/releases/tag/v2.10.2) 使用一键刷机工具完成一次 USB 覆盖升级以切换至新签名公钥，随后即可继续正常无线 OTA 至 `2.10.3` 及后续版本。

[v2.10.2 Release](https://github.com/fwz233-RE/C1auncher/releases/tag/v2.10.2) 提供两个核心文件：

- **`C1SlimInstaller-2.10.2-win-x64.exe`（Windows 一键刷机工具，推荐）**：单文件已内嵌完整的 2.10.2 签名核心固件与 ADB 工具，无需解压配套文件夹。插上数据线后自动识别 `MagicPen-*` 设备并检测当前状态，点击「确定刷入 2.10.2」即可全量更新启动器、包管理、32 灰阶引擎（含内置 30fps 动态响应表与 32 灰阶待机壁纸支持）、内置中文输入法（含终端 UTF-8 中文输入修复）、新公钥与仓库配置，并自动清理 `/usr/data` 旧版本残留（保留 Wi-Fi 配置及 `/storage` 中的个人文件与已装普通应用；原厂未刷机设备会在确认新核心运行后删除 `/usr/bin/d261`）。
- **`C1ancher-2.10.2-firmware-bundle.zip`（完整离线固件压缩包）**：包含全部 2.10.2 签名核心二进制、新公钥 `core.ed25519.pub`、仓库配置、开机 ADB 脚本、默认壁纸与 `neofetch`，以及完整 `SHA256SUMS` 校验清单。

## 从这里开始

1. 阅读 [设备应用开发入门](docs/app-development.md)；若使用 AI 辅助开发，可直接将 [AI Agent 开发速查手册](docs/ai-agent-guide.md) 整篇复制作为上下文。
2. 查阅硬件接口手册：[显示开发手册（黑白 / 静态 32 灰阶 / 动态 30fps 灰阶）](docs/display-sdk.md) 与 [中文输入法接入指南](docs/ime-sdk.md)。
3. 从 [最小 C 应用](examples/hello/README.md) 开始，或参考下面的完整应用。
4. 从 [发布器 1.1.0](https://github.com/fwz233-RE/C1auncher/releases/tag/publisher-v1.1.0) 下载 `C1Slim-Publisher-1.1.0.zip`，解压后保留整个目录，双击 EXE 可自助注册作者和发布应用。
5. 按 [打包与发布说明](docs/publishing.md) 上传应用。用户在设备 APP 列表刷新后自行下载安装。

## 源码目录

- [`C1ancher/`](C1ancher/README.md)：主界面、启动器、应用包管理、保活守护、核心更新和测试；Windows 安装器源码仅在本地保留。
- [`App/hello/`](App/hello/README.md)：Go 屏幕与按键示例；[`App/c1device/`](App/c1device/README.md) 提供共用设备接口。
- [`App/book-reader/`](App/book-reader/README.md)：阅读器。
- [`App/anki/`](App/anki/README.md)：离线类 Anki 间隔重复背单词应用（支持 Anki 导出的 TXT/TSV 词表、SM-2 算法与内置 IPA 音标点阵字库）。
- [`App/music-player/`](App/music-player/README.md)：音乐播放器。
- [`App/pic/`](App/pic/README.md)：图片浏览器（支持 32 灰阶全屏预览、32 灰阶待机壁纸伴生保存与旧核心黑白回退）。
- [`App/c1video/`](App/c1video/)：动态 32 灰阶 `.c1v` 视频播放器（基于 `C1ancher epd session`）。
- [`App/usb-audio/`](App/usb-audio/README.md)：USB 声卡/麦克风桥接（UAC1 48 kHz）。
- [`App/pelican/`](App/pelican/README.md)：骑自行车的鹈鹕动画（36 帧 32 灰阶 30fps 动态播放、暂停高清定格，兼容旧核心黑白回退）。
- [`App/badapple/`](App/badapple/README.md)：内置动画、安装即用的 Bad Apple 单色帧播放器及电脑端素材预处理工具（当前无声）。
- [`App/refresh-test/`](App/refresh-test/README.md)：屏幕刷新测试，支持 `KERNEL`/`FAST_BW`/`GRAY32`/`DYN32` 四模式切换、全键盘调速、可拍摄帧编号及提交时序日志。
- [`App/cardenza-synth/`](App/cardenza-synth/README.md)：CardenzaSynth 四轨 Groovebox 合成器与四步交互式八音盒引导（296×152 墨水屏适配、中文拼音工程命名、内置采样包与一键 WAV 导出）。
- [`Pinao/`](Pinao/README.md)：原版钢琴应用；保留原目录拼写与既有配置数据。
- [`NewPiano/`](NewPiano/README.md)：独立钢琴工作台（与原版 `Pinao` 数据/配置完全隔离，接入 `C1ancher epd session` `FAST_BW` 差分快刷并兼容旧核心回退）。
- [`term-ime/`](term-ime/README.md)：Linux 终端中文输入法独立源码（Rime + OpenCC）；[`integration/`](term-ime/integration/README.md) 提供独立服务和纯 C17 客户端。中文输入法已自 `C1ancher 2.10.0` 起内置随核心 OTA 分发并向第三方应用开放，接入说明见 [中文输入法接入指南](docs/ime-sdk.md)；独立构建、预编译词典及验证边界见该目录文档。
- [`ChiChuGames/`](ChiChuGames/README.md)：87 款经典游戏合集（平台显示层已接入 `C1ancher epd session` `FAST_BW` 差分快刷，旧核心自动回退）。
- [`examples/hello/`](examples/hello/README.md)：不依赖其他项目的终端应用示例。
- [`simulator/`](simulator/README.md)：QEMU MIPS 应用兼容环境，在电脑上显示原版电子纸画面、输入按键、播放音频，并调试本地编译的核心和应用。

公开源码统一在本仓库维护。服务器、发布器、InkWars 和 Windows 安装器源码仅在本地保留，不随本轮源码提交上传；发布器的使用方法见 [打包与发布说明](docs/publishing.md)。旧版本提交和标签保留；核心源码位于 `C1ancher/`，旧文档中的仓库根构建命令需先进入该目录。

维护者的唯一主项目目录为 `D:\c1slim`，发布材料统一归档到项目内的 `build/release-<version>/`，不再维护盘符根目录下的平行发布源码目录。`build/`、凭据、个人数据和本地运行记录不提交到 GitHub。

## 目标设备与构建

设备屏幕为 296×152 电子纸，使用实体键盘。`C1ancher 2.10.0+` / `2.10.1` 统一支持三种显示模式（全版本兼容的 1-bit 黑白、静态 32 灰阶与动态 30fps 32 灰阶，详见 [显示开发手册](docs/display-sdk.md)）。设备程序的目标为 Linux、MIPS 小端、ELF32、o32、MIPS32/MIPS32r2、双精度硬浮点、静态链接。电脑上的 Windows EXE、APK 或 x86 Linux 程序不能作为设备应用上传。

核心组件使用 C 和 MIPS 交叉工具链；普通应用也有 Go 示例。具体依赖和命令见 [开发入门](docs/app-development.md) 以及各应用 README。

发行包及验证范围见 [2.0.0 发行说明](docs/release-v2.0.0.md)，源码自动化验证见 [验证记录](docs/open-source-validation.md)。用户空间安装包与普通应用包都不是整机分区镜像。

## 使用与安全
- 发布工具作为 Release 附件分发；程序、公开服务器地址和验签公钥一起提供。
- 系统备份、原厂固件、个人书籍/音乐/图片、运行日志、令牌和私钥不属于源码分发范围。
- 自助注册后，首次成功发布的新应用归作者独占维护；显式 `-open` 仍为匿名发布，不提供独占权。已有受保护应用和系统核心不能被他人覆盖。
- HTTP 上传不加密，签名不代表恶意代码审核，设备应用目前没有沙箱隔离。详细限制见 [发布说明](docs/publishing.md)。

## 许可证

设备端和普通应用自研源码沿用现有 [GNU GPL v3](C1ancher/LICENSE)，覆盖范围见根 [LICENSE](LICENSE)。各组件有独立许可时遵循其声明；第三方库、字体、图片和其他素材不因放入本仓库而变更许可证。汇总见 [第三方与组件许可说明](THIRD_PARTY_NOTICES.md)。
