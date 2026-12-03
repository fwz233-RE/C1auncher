# c1device 共享设备模块

供同级 `book-reader`、`music-player`、`pic`、`c1video`、`anki` 等 Go 应用通过 `replace c1device => ../c1device` 使用。请保留 `App/` 的相对目录结构。

这个模块集中放置设备屏幕、按键、文本、存储校验与输入法等共用适配；具体接口以本目录 Go 源码为准。在本目录运行 `go test ./...` 和 `go vet ./...`，完整应用构建与设备验证仍在各应用目录进行。

开发入门见 [仓库文档](../../docs/app-development.md)。自研代码许可见根 [LICENSE](../../LICENSE)，Go 模块依赖按其原有许可证使用。

## 屏幕显示与 32 灰阶 / 动态高刷 EPD 接口

- **黑白 1-bit（`Platform.Draw`）**：通过内核 `/dev/epaper_lcd` 与 sysfs 控制全刷/快刷，自动遵守 `fast_refresh_only` / `refresh` 写入顺序及退出交还。
- **静态 32 灰阶（`Gray32Platform`）**：可通过类型断言检查 `SupportsGray32()`（调用 `C1ancher epd probe`），支持时调用 `DrawGray32(Gray32Frame, GrayOptions)`（支持 `GrayClearNative` / `GrayClearFastWhite` / `GrayClearNone` 与可选 `Region`，并自动透传 `C1_APP_LEASE_FD`），不支持时安全回退到 1-bit `Draw`。
- **常驻高刷会话（`OpenEPDSession`，`linux && mipsle`）**：拉起 `C1ancher epd session`（自动透传 `C1_APP_LEASE_FD`），提供 `DrawStaticGray32`、`DrawFastBW`、`BeginDynamic`、`DrawDynamicFrame`、`EndDynamic` 与 `Close`（自动发送 `HANDOFF` 交还控制权）。`C1ancher 2.10.1+` 可省略 `ResponseTablePath`，动态模式按需自动加载核心内置响应表。

完整帧格式、协议与安全规范见 [显示开发手册](../../docs/display-sdk.md)。

## 应用存储可用性

`RequireStoragePath(path)` 供阅读器和音乐播放器在启动与写入前调用。对 `/storage` 及其后代路径，沿用包管理器的独立文件系统检查：挂载根必须是真目录且设备号不同于 `/`；再检查只读状态、已有路径节点的符号链接与跨文件系统情况。检查失败返回错误，不创建目录、不挂载分区、不回退 `/usr/data`。其他显式自定义路径按调用者意愿使用，便于主机测试。

这是可用性检查，不是跨检查和写入的原子文件系统操作，不能防止并发强制卸载/恶意路径替换。共享库没有全局启用检查，其他应用原有行为不变。

## 内置中文输入法接入

`OpenIME()` / `OpenIMEAt()` / `IMESupported()` 提供纯 Go（零 CGO）Wire v1 客户端，直接连接 `C1ancher` 内置并托管的中文输入法服务（默认 `/run/c1-ime/socket`，支持 `C1_IME_SOCKET` 覆盖）。完整用法与焦点/密码安全规范见 [中文输入法接入指南](../../docs/ime-sdk.md)。
