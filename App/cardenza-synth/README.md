# CardenzaSynth for C1-Slim

将 [CardenzaSynth](https://github.com/203-Systems/CardenzaSynth)（四轨 Groovebox + AMY / Plaits / DX7 / Juno / Sampler / Drums / SoundFont / Vocal 音源引擎）完整移植到 **快易典 C1-Slim / MP-D261**（Ingenic X1600 MIPS32r2、296×152 墨水屏、40 键实体键盘、ES8326 声卡），并内置参考官网 [A music box is a sequencer](https://cardenza.203.io/guide/music-box/) 打造的 **四步交互式八音盒引导动画**，同时原生接入 `C1ancher` 的灰阶/快刷显示协议与 `/run/c1-ime/socket` 中文拼音输入法。

## 特性概览

- **四步交互式八音盒引导（启动即达，随时 `Shift+G` 重开，`P` 切换「小星星 / 卡农 / 晴空」三首内置曲目，`空格` 暂停/继续）**：
  - **1/4 八音盒圆筒**：3D 旋转圆筒 + 4×4 Bayer 抖动阴影 + 8 根金属梳齿实时弯折回弹发声。
  - **2/4 四台八音盒合奏**：2×2 同屏展示 4 台同步旋转的 3D 八音盒（`T1 鼓` / `T2 钢琴` / `T3 和弦` / `T4 贝斯`），按 `Q/W/E/R` 可实时开关每一轨。
  - **3/4 展开为 16 步音序器**：圆筒平滑展开为 8 音高 × 16 步钢琴卷帘，按 `↑/↓` 或 `空格` 可切换四轨合奏演示。
  - **4/4 交互步进格与 4×4 键映射**：用 `Q–I` / `A–K` 直接点亮 16 个步进格、`Z–M/DEL` 切换音高试听，右侧 4×4 虚拟键灯同步闪烁；按 `OK` / `Enter` 无缝进入完整四轨工作台。
- **完整 CardenzaSynth 四轨工作台（296×152 重排）**：
  - 左侧 240×135 保留完整 Groovebox UI（默认高对比浅色主题适配墨水屏）。
  - 右侧 56×152 绘制 **4×4 虚拟步进灯阵**、当前键层（`PAD` / `GRID`）、四轨指示、BPM/音量与刷新模式。
  - 底部 240×16 绘制 **8 列虚拟 PAD 灯条** 与中文工程标题/操作提示。
- **双通道墨水屏驱动**：
  - 在 C1ancher 2.10.0+ 上自动对接 `C1ancher epd session`（支持快刷黑白、静态 32 灰与动态灰阶，透传 `C1_APP_LEASE_FD`，退出发 `Handoff` 归还屏幕）。
  - 在旧版核心或 QEMU 模拟器上自动无缝回退到 `/dev/epaper_lcd` + 4×4 Bayer 抖动快刷。
- **中文拼音输入法（`c1_ime_client.h`）**：
  - 仅在命名/搜索弹窗聚焦时连接 `/run/c1-ime/socket`，失焦或退出立即断连，严格遵循 fail-closed 原则。
  - 工程文件保持与上游 100% 兼容的 ASCII `.ccproj`，中文工程名自动持久化在 `c1_labels.tsv` 并通过 C1ancher 内置 30,064 字 CJK 点阵字体（SIL OFL 1.1）渲染。
- **低延迟音频、内置采样包与一键 WAV 导出**：
  - 独立高优先级音频线程通过 `16 KiB` 管道喂给 `/usr/bin/aplay -D hw:0,0 -B 64000`（44.1 kHz → 48 kHz 线性重采样 + 2048 点正弦查表 + 小喇叭软限幅），刷屏绝不卡音、零破音。
  - `/usr/bin/arecord` 48 kHz 全双工麦克风采样录音具备 16-bit 字节对齐保护与一阶 DC 直流阻断滤波；首次启动自动在 `Samples/` 写入 4 个即用采样乐器（`MUSICBOX` / `KALIMBA` / `ELECTRIC-EP` / `WARM-BASS`），打开 Sampler 引擎即可直接弹奏。
  - 按 `Shift+E` 一键将当前 Groovebox 编曲（按当前 BPM 自动对齐 2 小节）或八音盒旋律导出为 44.1 kHz 立体声 WAV 至 `/storage/mtp/Music/`，可在掌机音乐播放器或 USB MTP 中直接播放。

## 按键速查（40 键映射 56 键）

- **全局**：`空格` 播放/暂停，`OK`/`Enter` 确认，`↑`/`↓` 加减参数，`返回` 切场景/关弹窗，`←` 翻页，`→`/`L` 切换 `PAD`/`GRID` 键层，`音量+/-` 调音量，`Home` 或 `Shift+返回` 退出应用，电源键完全交还系统核心。
- **演奏层（`PAD`）**：`Q–I`、`A–K`、`Z–M/DEL` 映射三排演奏垫/鼓垫，`P` 打开菜单（`FN`，弹窗期间自动切到 `GRID` 层方便直接选格，关闭后自动还原），`O` 按住为 `CTRL`。
- **步进层（`GRID`）**：`Q–I` 对应步进 1–8，`A–K` 对应步进 9–16，`Z–M/DEL` 保留为实时演奏键，支持左手按音、右手点格。
- **快捷组合**：`Shift+G` 八音盒引导，`Shift+N` 中文工程命名（拼音输入法），`Shift+E` 导出 WAV 到 `/storage/mtp/Music`，`Shift+S` 打开 `SETUP` 设置页，`Shift+M` 切换刷新模式，`Shift+H` 中文按键帮助。

## 构建与验证（Windows PowerShell / WSL）

构建前需先检出上游 [203-Systems/CardenzaSynth](https://github.com/203-Systems/CardenzaSynth) 及其子模块（默认自动查找 `App/cardenza-synth/third_party/CardenzaSynth` 或通过 `-DCARDENZA_SYNTH_ROOT=...` 指定）：

```bash
cd App/cardenza-synth
git clone --recursive https://github.com/203-Systems/CardenzaSynth.git third_party/CardenzaSynth
# 已验证基线提交：9fdc9b32221a49aa259d4857ece1909b0a18f062
```

```powershell
# Windows 一键测试 + 交叉编译 + 打包发布目录 + 推送到 C1-Slim
.\App\cardenza-synth\build.ps1 -Version 0.3.0 -Package -Push -Device MagicPen-967fa9
```

```bash
cd App/cardenza-synth

# 1. 主机构建 + 单元测试
make host-test

# 2. 生成 296x152 预览图与 4 秒音频演示 WAV（无需实机）
./build-host/cardenza-synth --preview ./build-host/preview
./build-host/cardenza-synth --demo-wav ./build-host/demo.wav

# 3. 静态 MIPS32r2 硬浮点交叉编译 + ELF ABI 核验
make verify
```

## 许可证与第三方说明

自研适配层与八音盒引导源码沿用本仓库根目录 [GNU GPL v3](../../C1ancher/LICENSE)；上游合成器、字体与输入法客户端的来源及许可说明见 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)。
