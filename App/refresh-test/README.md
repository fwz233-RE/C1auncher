# Refresh Test — 屏幕刷新测试

独立应用，ID `refresh-test`，版本 `0.1.2`。适用于 C1-Slim 的 296×152 电子纸屏幕，覆盖内核 1-bit 与 `C1ancher 2.10.0+/2.10.1` 全部 4 种显示模式。安装后直接运行，无须素材、字体或额外依赖，不替换 Bad Apple。

用途：结合手机原始录像和程序 CSV 日志，对比内核快刷、`epd session` 差分黑白快刷、静态 32 灰阶（`fast`/`native` 清屏）与动态 30fps 32 灰阶流的提交时序、灰阶线性度、流畅度与残影表现。**应用本身无法测出物理显示帧率，屏幕上的 WAIT 表示软件等待/目标间隔。**

## 四种显示模式（按 `B` 切换）

启动时自动执行只读 `C1ancher epd probe` 探测硬件直驱能力；旧核心（`< 2.10.0`）不支持新模式时，按 `B` 不会崩溃，而是保持在 `KERNEL` 并在状态栏显示 `EPD N/A`。

1. **`KERNEL`（默认，全版本兼容）**：原有内核 `/dev/epaper_lcd` 1-bit 快刷通道，完全兼容旧核心。等待范围 `100ms..2000ms`。
2. **`FAST_BW`（需 `C1ancher 2.10.0+`）**：`C1ancher epd session` 差分 1-bit 快刷（`DrawFastBW`），新测试段首帧执行快速清白基准，后续帧仅对变化像素施加差分脉冲。支持更快间隔 `33ms..2000ms`（可用 `U` 选 `50ms`、`I` 选 `33ms`）。
3. **`GRAY32`（需 `C1ancher 2.10.0+`）**：`C1ancher epd session` 静态 32 灰阶（`DrawStaticGray32`），画面包含完整 `0..31` 共 32 级灰阶校准条（每级 8px 宽）与运动/交替灰阶图案，便于目视和拍照验收 32 灰阶线性度与清屏残影。新测试段首帧默认 `native` 清屏建立干净基准，测试帧默认 `fast` 清白，按 **`G`** 可在 `FAST` / `NATIVE` 清屏模式间切换。等待范围 `100ms..2000ms`。
4. **`DYN32`（需 `C1ancher 2.10.0+`，`2.10.1+` 开箱即用）**：`C1ancher epd session` 动态 30fps 32 灰阶流（`BeginDynamic` + `DrawDynamicFrame`），启动会话时省略 `--response-table` 自动复用 `2.10.1` 内置响应表。切入后默认 `33ms`（`30FPS` 引擎内置节拍），支持 `33ms..1000ms`（`I:33ms` / `U:50ms` / `Y:100ms` .. `Q:1000ms`）。若运行在缺少响应表的 `2.10.0` 环境，会在状态栏提示 `DYN N/A` 并安全回退到 `KERNEL`。

> 硬件安全保护：`DYN32` 在 `SETTLE`（2 秒保持）、暂停、打开帮助页时均保持面板高压关闭（改为静态绘制）；暂停、打开帮助、切换模式/图案/速度、清理、按 `X`/`Back`/收到终止信号或到达 30 分钟自动退出上限时，程序会立即调用 `EndDynamic()` 下高压并执行 `HANDOFF` 关闭 `epd session`，写回 `fast_refresh_only=0` 并安全交还桌面显示。

## 全键盘操作

启动默认 `KERNEL` 模式、`MOVE` 图案、`700ms` 等待。进入新测试段时执行全刷/清屏基准，再保持 2 秒（`SETTLE`），随后开始运动。

- **`B`**：依次切换显示模式 `KERNEL` → `FAST_BW` → `GRAY32` → `DYN32` → `KERNEL`（旧核心显示 `EPD N/A` 并保持 `KERNEL`）。
- **`G`**：在 `GRAY32` 模式下切换测试帧清屏方式 `FAST`（快速清白无黑闪）/ `NATIVE`（原厂全刷清残影），并开启新测试段。
- 直接按字母键调速：`Q`：1000ms；`W`：700ms；`E`：500ms；`R`：300ms；`T`：200ms；`Y`：100ms；**`U`：50ms**；**`I`：33ms**（`U`/`I` 在 `FAST_BW`/`DYN32` 生效，在 `KERNEL`/`GRAY32` 自动钳位至 `100ms`）。外接键盘数字 `1～8` 可作为别名。
- 右方向键或 `+` / `=`：等待时间减小（提交更快，100ms 以上步进 50ms，以下支持 100→50→33ms）。
- 左方向键或 `-`：等待时间增加（提交更慢，33→50→100ms，以上步进 50ms）。
- 范围按模式自动约束：`KERNEL`/`GRAY32` 为 `100～2000ms`，`FAST_BW` 为 `33～2000ms`，`DYN32` 为 `33～1000ms`（安全低于 2000ms 动态空闲超时）。只响应按下，不使用长按自动连发。
- `M` / Tab：依次切换 `MOVE`、`FLIP`、`SCENE`。
- 空格 / Enter / OK / `P`：暂停或继续。暂停时如处于 `DYN32` 会立即下高压并定格静态 32 灰阶帧；继续时新建测试段并清理。
- `C`：新建测试段并全刷/清屏，保持当前暂停状态。
- `H`：帮助，自动暂停（`DYN32` 会立即下高压）；关闭帮助后仍保持暂停，再按空格继续。
- `X` / Esc / 返回 / HOME：退出，下高压并 `HANDOFF` 关闭 `epd session`，保存日志，恢复 `fast_refresh_only=0` 并返回桌面。
- 电源键留给系统。休眠期间的数据不宜用于同一组测量，唤醒后按 `C` 开新测试段。

切换模式、速度或图案会开启新的测试段 `S`，执行一次基准清理和 2 秒保持；如果原本暂停，则仍暂停。请逐档测试，每档录 20～30 秒，避免连按切换导致连续全刷。

**FLIP 为高对比交替，可能引起不适；有光敏性风险者请跳过此图案，出现不适立即暂停或退出。** 默认 30 分钟自动退出。

## 三种测试图案

1-bit 模式（`KERNEL` / `FAST_BW`）输出 `5624` 字节原始 1-bit 帧；32 灰阶模式（`GRAY32` / `DYN32`）输出 `44992` 字节 `0..31` 灰阶帧（`0=纯白` .. `31=纯黑`）：

- **`MOVE`**：1-bit 模式为黑色矩形 4 秒往返；32 灰阶模式顶部展示完整 `0..31` 32 级灰阶校准条，下方为 32 灰阶平滑渐变块 4 秒往返，便于同时检查灰阶线性度与运动残影。
- **`FLIP`**：1-bit 模式为中间 `250×60` 区域按帧号奇偶交替黑白；32 灰阶模式顶部 32 级校准条奇偶反转（`r ↔ 31-r`），下方 4 档灰阶块交替切换（`31/21/10/0` ↔ `0/10/21/31`），测试灰阶互切与残影。
- **`SCENE`**：1-bit 模式为 5 个运动圆形；32 灰阶模式顶部保留 32 级校准条，下方为行进灰阶正弦波与 5 个径向 32 灰阶渐变球体，适合验收 `DYN32` 30fps 动态灰阶表现。

没有现场视频解码、媒体解压或整帧去重，每次尝试均有递增帧编号。

## 屏幕信息和录像

- 抬头第一行：`REFRESH TEST / <模式> / <图案>`（`GRAY32` 额外显示 `FAST` 或 `NATIVE` 清屏模式）。
- 抬头第二行：`WAIT n MS / Sxxxx / <状态>`（运行/暂停/保持；若旧核心不支持 EPD 或缺少响应表会附加 `EPD N/A` / `DYN N/A`）。
- `Fxxxxxxxx`：整个会话中每次绘制尝试的编号；`Txxxxxx MS`：当前测试段的场景时间（`DYN32` 33ms 档额外显示 `30FPS`）。
- 画面中间两排编码：24 位帧编号（低 24 位，左高位右低位，上排黑=1、下排反码），在 1-bit 与 32 灰阶模式下布局完全一致。
- 两侧固定纯黑（rank `31`）与纯白（rank `0`）参考区域。
- `LOG OK` / `TMP LOG` / `NO LOG`：日志状态。

建议手机固定、镜头正对全屏、锁定对焦曝光、使用无频闪光照。优先 120/240fps，至少 60fps。2 秒保持只是试验流程约定，**并非来自驱动的显示完成信号**。

## 日志位置与含义

自动在设备 `/storage/mtp/RefreshTest/` 创建独立 `refresh-日期-随机值.csv`（主目录不可写时回退 `/tmp/RefreshTest/` 并显示 `TMP LOG`）。

CSV 字段：

- `kind`：`session` / `segment` / `ready` / `key` / `full` / `ui` / `sample` / `dyn-end` / `epd-fallback` / `dyn-fallback` / `exit` / `open-error`。
- `id`、`segment`、`backend`、`pattern`、`wait_ms`：尝试编号、测试段、显示模式（`KERNEL`/`FAST_BW`/`GRAY32`/`DYN32`）、图案与等待参数；事件行编号为 `0`。
- `start_us`、`end_us`：相对会话启动的单调时间（微秒），分别在绘制调用前后采样。
- `scene_us`：生成画面时的场景时间；渲染发生在 `start_us` 之前。
- `full`：是否请求全刷/基准清理。
- `status`：`accepted` / `busy` / `error` / `event`。
- `detail`：会话版本、清屏模式（`clear=fast`/`clear=native`）、动态下高压原因或错误信息。

## 开发与验证

在电脑 `App/refresh-test` 目录运行：

    go test -v ./...
    go vet ./...
    go run . --preview preview-gray32.png --backend gray32 --pattern scene
    .\build.ps1 -Version 0.1.2

默认输出为仓库根 `build/catalog-payload/refresh-test/refresh-test`。构建脚本执行宿主机测试与 `vet`、Linux MIPS 小端硬浮点静态交叉编译与 `vet`、ELF 校验，并附带许可证与本说明。

可选命令行参数：`--backend kernel|fast_bw|gray32|dyn32`、`--clear fast|native`、`--interval 33ms..2s`、`--pattern move|flip|scene`、`--duration 1s..1h`、`--log-dir PATH`、`--preview PATH`、`--version`。
