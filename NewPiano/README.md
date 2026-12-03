# NewPiano 0.1.0 — 掌上差分快刷音乐工作台

NewPiano 是面向 C1-Slim / MP-D261 设备的独立掌上合成器与多页 16 步音序器应用（应用 ID：`newpiano`，显示名：**NewPiano**，版本：`0.1.0`）。

## 特性与显示改造

- **硬件差分快刷（`C1ancher epd session` / `FAST_BW`）**：
  - 启动时调用 `C1ancher epd probe` 探测系统直驱支持（支持通过 `C1_EPD_BIN` 覆盖核心路径，默认 `/usr/data/c1/bin/C1ancher`）。
  - 支持 `C1ancher 2.10.0+` 时，开启常驻二进制会话（`C1E1`/`C1R1` 协议），正确 `dup` 并透传 `C1_APP_LEASE_FD`（或本进程租约 fd）至 `--lease-fd 3`。
  - 独立异步写屏协程只保留最新帧，首帧使用 `FAST_BW`（`force_initial_white=1`），日常 16 格音序器走格与按键高亮使用 `FAST_BW` 差分快刷（`flags=0`），实现低延迟跟手刷新、零黑闪、零音频阻塞。
  - 若 `epd session` 中途报错，自动安全关闭会话、以内核全刷重建像素平面并降级回 `/dev/epaper_lcd` 继续工作。
  - 在旧版核心（`< 2.10.0`）或不支持的环境下自动回退原有 `/dev/epaper_lcd` 内核通路。
  - 退出时按顺序停止音频与写屏协程，发送 `HANDOFF` 并等待子进程退出，随后释放输入设备、显示设备与独占租约。

## 独立存储与环境变量

NewPiano 与其他应用完全隔离，互不读写彼此的数据目录、导出目录或环境变量：

- 应用 ID / 二进制名：`newpiano`
- Go Module：`newpiano`
- 设备工程目录：`/storage/c1/newpiano/song.json`（不触碰任何其他应用目录）
- 运行诊断记录：`/storage/c1/newpiano/last-session.json`
- WAV 导出路径：`/storage/mtp/Music/NewPiano/newpiano-YYYYMMDD-HHMMSS-NNNNNNNNN.wav`
- 环境变量：
  - `C1_NEWPIANO_DATA_DIR` / `NEWPIANO_DATA_DIR`：覆盖工程数据目录
  - `C1_NEWPIANO_EXPORT_DIR` / `NEWPIANO_EXPORT_DIR`：覆盖 WAV 导出目录
  - `C1_EPD_BIN`：覆盖 `C1ancher` 可执行文件路径（默认 `/usr/data/c1/bin/C1ancher`）
  - `NEWPIANO_TEST_PREVIEW_DIR` / `NEWPIANO_PAGE_PREVIEW_DIR`：宿主机测试预览图输出目录

## 按键说明

- `A W S E D F T G Y H U J K`：弹奏音符
- `C / V / B / N`：底鼓 / 军鼓 / 踩镲 / 拍手
- `Q`：切换音色（PIANO / BELL / CHIP）
- `Z / X`：八度升降；音量键：音量调节
- `Space`：循环播放 / 停止；`R`：自动录制 / 逐格录制
- `Left / Right`：逐格步进；`Up / Down`：BPM 调节；按住音符 + `Right`：延音（Tie）
- `I / O`：短按翻页 / 长按插入新页
- `Enter`：手动保存；`P`：导出 WAV；`Del` 连按两次：清空格/清页
- `L`：打开/关闭帮助；`Home / Back / Esc`：保存并退出

## 测试与构建

```powershell
cd D:\c1slim\NewPiano
.\build.ps1 -Version 0.1.0
```

默认编译产物输出至 `D:\c1slim\build\catalog-payload\newpiano\newpiano`（静态链接 ELF32 little-endian MIPS32r2 o32 hard-float），构建前自动运行 `go test ./...`、`go vet ./...`，构建后执行原生 ELF ABI 校验。
