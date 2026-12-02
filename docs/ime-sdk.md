# 中文输入法接入指南（内置系统服务 & 第三方应用 SDK）

从 **C1ancher 2.10.0** 开始，中文拼音输入法（基于预编译 Rime + OpenCC 简繁转换）已直接合并进核心主程序 `C1ancher`，随常规 4 组件核心 OTA（`C1ancher`、`c1pkg`、`C1ancher-launcher`、`c1updater`）自动下发，不再需要单独安装 `c1-ime` 应用包。

## 1. 运行架构与默认端点

- **自动托管**：`C1ancher` 启动桌面后自动在后台将内嵌的输入法运行时按 SHA-256 校验解压到 `/storage/c1/ime-runtime/versions/<digest16>/`（首次冷解压约 5.5 MiB 压缩包，后续启动直接走磁盘缓存，不占额外桌面常驻内存），并拉起 `c1-ime-service` 监听 Unix `AF_UNIX` `SOCK_SEQPACKET` 套接字：
  - 默认套接字路径：`/run/c1-ime/socket`（可通过环境变量 `C1_IME_SOCKET` 覆盖以便本地测试）
  - 用户自学习词库目录：`/storage/c1/ime`（核心升级与重装不会清除）
- **崩溃自愈**：服务异常退出或被 `SIGKILL` 杀死后，`c1-ime-service` 会在下次启动时安全清理已失效的残留套接字，`C1ancher` 主循环按指数退避（2s → 5s → 15s → 30s）自动重启；用户按 `Shift+Space` 时也会立即触发一次限流自愈重启。
- **核心命令行入口**（可用于排查或独立测试）：
  - `C1ancher ime status [--socket PATH] [--runtime-root DIR]` — 查看内嵌包摘要、解压状态与服务就绪状态。
  - `C1ancher ime prepare [--runtime-root DIR]` — 手动校验并解压内嵌输入法运行时，输出 `exe=` 与 `shared_data=`。
  - `C1ancher ime service [--socket PATH] [--user-data DIR] [--runtime-root DIR]` — 确保运行时就绪后前台 `exec` 启动输入法服务。

## 2. 第三方应用的三种使用方式

### 方式 A：纯终端应用（零代码改动）

在设备内置 `TERMINAL` 中运行的终端程序，用户随时可按 `Shift+Space` 切换中文/英文。输入法确认后直接将 UTF-8 中文文本写入终端 PTY；输入拼音时：
- 左右键移动候选高亮，`Volume+` / `Volume-` 翻页
- `Space`、`Enter`、短按 `OK`（组合键 `OK+字母` 仍为 `Ctrl+字母`）或 `Shift+Q..T`（数字 1~5）选词
- `OK+C`（`Ctrl+C`）或 `Back`（`Esc`）取消当前拼音组字

### 方式 B：Go 图形应用（`App/c1device`，纯 Go 无 CGO）

同级 `App/` 下的 Go 应用已通过 `replace c1device => ../c1device` 引用共享设备库，直接调用内置客户端即可接入 `/run/c1-ime/socket`：

```go
if c1device.IMESupported() {
    ime, err := c1device.OpenIME() // 自动读 C1_IME_SOCKET 或 /run/c1-ime/socket，并校验 Ready
    if err == nil {
        defer ime.Close()

        if _, err := ime.SetChinese(true); err != nil {
            // 降级为英文直出
        }

        // 在事件循环中转发按键（支持 c1device.Event 或 X11 keysym）
        resp, mapped, err := ime.SendEvent(ev)
        if err != nil {
            // 传输失败已自动 fail-closed 关闭连接，请勿重放未确认按键
            ime = nil
        } else if mapped {
            if resp.Commit != "" {
                text += resp.Commit
            }
            if !resp.Consumed() {
                // 按键未被输入法消费，按普通应用按键处理
            }
            // 使用 resp.Preedit 与 resp.Candidates（最多 5 个 UTF-8 候选词）绘制候选条
            // 选词用 ime.Select(idx)，翻页用 ime.PageNext() / ime.PagePrev()，取消用 ime.Cancel()
        }
    }
}
```

### 方式 C：C / C++ 应用（纯 C17 客户端 SDK，零 Rime / C++ 依赖）

直接编译链接 [`term-ime/integration/c1_ime_client.c`](../term-ime/integration/c1_ime_client.c) 并包含 [`term-ime/integration/c1_ime_client.h`](../term-ime/integration/c1_ime_client.h)（协议定义见 [`term-ime/integration/protocol.h`](../term-ime/integration/protocol.h)）：

```c
#include "c1_ime_client.h"
#include <poll.h>

struct c1_ime_client ime = C1_IME_CLIENT_INIT;
if (c1_ime_connect(&ime, NULL) == 0) {
    struct c1_ime_request req = {C1_IME_OP_STATUS, 0, 0, 0};
    struct c1_ime_response res;
    if (c1_ime_send(&ime, &req) == 1) {
        struct pollfd pfd = {c1_ime_client_fd(&ime), POLLIN, 0};
        if (poll(&pfd, 1, 2000) == 1 && c1_ime_receive(&ime, &res) == 1 &&
            (res.flags & C1_IME_READY)) {
            /* 发送 C1_IME_OP_MODE(C1_IME_MODE_CHINESE) 切换中文，再发送 C1_IME_OP_KEY 等 */
        }
    }
    c1_ime_close(&ime);
}
```

> 完整的协议字节布局、错误码与非阻塞状态机约定见 [`term-ime/integration/README.md`](../term-ime/integration/README.md)。

## 3. 安全与焦点约束

1. **单焦点独占**：`c1-ime-service` 同一时刻只服务一个聚焦客户端；新连接会踢掉旧连接。应用**只在文本输入框获得焦点时连接**，失焦、切页或退出时必须立即调用 `Close()` / `c1_ime_close()`。
2. **密码框旁路**：密码输入场景请勿连接输入法（保持连接关闭）；若已连接，须先发送 `SetPassword(true)` / `C1_IME_OP_PURPOSE(C1_IME_PURPOSE_PASSWORD)` 并等待回包确认。
3. **Fail-Closed 原则**：传输超时或协议报错后，切勿把在途按键重放为普通应用命令（该键可能已在服务端提交）；应清空当前候选视图、关闭连接并安全回退英文输入。
4. **128 步组字上限（`IMEStatusLimit` / `C1_IME_STATUS_LIMIT`）**：当返回 `Status == IMEStatusLimit` 且同时带有 `IMEFlagReady | IMEFlagConsumed` 时，属于可恢复提示——服务端保留当前拼音与候选词，应用应保持连接并提示用户选词、退格或取消，而非直接断连。
