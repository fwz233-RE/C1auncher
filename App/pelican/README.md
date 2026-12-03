# 骑自行车的鹈鹕 / Pelican on a Bicycle

C1-Slim / MP-D261 独立小应用：进入即循环播放原创 32 灰阶矢量鹈鹕骑车动画，支持 `C1ancher 2.10.0+/2.10.1` 动态 30fps 灰阶、暂停高清定格与多级自动回退。无联网、无外部图片/视频/音频资源依赖。

## 画面与显示模式

`296×152` 矢量程序绘制，共 `36` 个周期循环帧（启动时预计算并缓存在内存中，32 灰阶帧缓冲约 `1.54 MiB`，运行时设 `SetMemoryLimit(16 MiB)`）。画面包含：

- 鹈鹕身体立体轮廓阴影、双层喉囊折痕、多层翅膀羽纹、高光长喙与眼神高光；
- 层次分明的前后双腿踩踏、轮圈内侧阴影、明暗交替旋转辐条与金属轮毂反光；
- 随起伏呼吸的地面投影、移动路面标线与远景视差淡灰云朵。

### 三级显示模式与自动降级

启动时先探测 `C1ancher epd probe`（通过 `c1device.Gray32Platform.SupportsGray32()`），按设备能力自动选择最佳后端：

1. **动态 30fps 32 灰阶（推荐，`C1ancher 2.10.0+/2.10.1+`）**：
   - 优先通过 `c1device.OpenEPDSession(IdleTimeoutMs: 2000)` 建连，默认不强制传 `--response-table`，直接兼容 `C1ancher 2.10.1+` 内置响应表自动加载与自愈；若在 `2.10.0` 上首次 `BeginDynamic` 失败且检测到 `/storage/c1/share/c1epd/pixel_response.bin`（或 `C1_EPD_RESPONSE_TABLE`），自动重连启用。
   - 以 `BeginDynamic(true)` + `DrawDynamicFrame(frame, 0)` 流畅 30fps 播放。
2. **差分黑白快刷（二级降级）**：
   - 当 `C1ancher epd session` 可用但缺少动态响应表，或用户显式传入大于 `250ms` 的 `--interval` 时，自动降级为 `DrawFastBW` 差分黑白快刷（默认 `150ms`），暂停时仍使用 `DrawStaticGray32` 高清定格。
3. **内核 1-bit 黑白通道（三级降级，旧核心 / PC 模拟器）**：
   - 当核心版本低于 `2.10.0`、内核指纹不匹配或在宿主机模拟器中运行时，完全回退到原有的 `/dev/epaper_lcd` 1-bit `platform.Draw` 路径（首帧全刷、后续快刷，默认 `750ms`），保持与旧核心 100% 兼容。

## 按键与退出清理

- **暂停 / 继续**：`OK` / `Pause` / 空格（或 `P`）
  - 动态模式下暂停会立即调用 `EndDynamic()` 关闭面板高压，并使用 `DrawStaticGray32(..., GrayClearFastWhite)` 渲染高清 32 灰阶静态定格；恢复时调用 `BeginDynamic(false)` 继续播放。
- **退出**：`Back` / `HOME` / `Q`（以及 `SIGINT` / `SIGTERM` / `SIGHUP`）
  - 退出前必定依次执行 `EndDynamic()`（若动态会话活跃）→ `session.Close()`（自动发送 `HANDOFF` 交还硬件并深睡）→ 关闭输入与平台设备 → 恢复桌面。

## 电脑预览

进入此目录执行：

```powershell
go run -tags headless . --preview preview.gif
```

生成 3 倍缩放（`888×456`）、36 帧无限循环、32 级灰阶调色板的 GIF 预览（不访问硬件）。可通过 `--interval` 调整帧间隔（合法范围 `30ms..5s`，如 `--interval 100ms`）；`--version` 打印版本信息且不打开屏幕。

## 构建与测试

Windows PowerShell：

```powershell
powershell -ExecutionPolicy Bypass -File .\build.ps1 -Version 0.1.2
```

脚本自动定位系统 `go` 或工作区 `.toolcache\go1.26.4\go\bin\go.exe`，依次执行：

1. 宿主机单元测试（`go test -tags headless ./...`）与静态检查（`go vet -tags headless ./...`）；
2. `GOOS=linux GOARCH=mipsle GOMIPS=hardfloat CGO_ENABLED=0` 交叉 `go vet` 与静态编译，输出至 `build/catalog-payload/pelican/pelican`。

发布信息：应用标识 `pelican`、显示名 `Pelican on a Bicycle`、入口 `pelican`。

## 许可

本目录原创代码及程序生成的鹈鹕图形按 GPL-3.0 发布，许可证正文见 `../../C1ancher/LICENSE`。依赖 `golang.org/x/image`（含 basicfont 位图字体）、`golang.org/x/sys`、`golang.org/x/text` 沿用各自许可，分发时保留其许可声明。
