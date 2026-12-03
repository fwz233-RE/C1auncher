# C1-Slim 应用开发速查手册（AI Agent 专用上下文）

> **使用方式**：本文件可直接整篇复制给 AI Agent（Claude / Codex / Gemini / Cursor 等）作为 C1-Slim（MP-D261）应用开发的完整硬件接口、ABI、显示、输入法与避坑上下文。详细规范另见 [`docs/display-sdk.md`](display-sdk.md)、[`docs/ime-sdk.md`](ime-sdk.md) 与 [`docs/app-development.md`](app-development.md)。

---

## 1. 目标硬件、强制 ABI 与一行构建命令

- **平台**：Linux（实机内核 5.10.186），**ELF32、MIPS 小端（`mipsle`）、o32 ABI、MIPS32r2、双精度硬浮点、完全静态链接（无 `INTERP` / 无 `NEEDED`）**。
- **屏幕**：`296 × 152` 电子纸（支持 1-bit 黑白、静态 32 灰阶、动态 30fps 32 灰阶）。
- **输入**：实体矩阵键盘（`/dev/input/event0`）+ GPIO 按键（`/dev/input/event1`），无触摸屏。
- **核心二进制**：`/usr/data/c1/bin/C1ancher`（当前核心版本 `2.10.2`，内置 32 灰阶/动态 EPD 底座与 `C1RESP01` 响应表、支持 32 灰阶待机壁纸 `wallpaper.gray32`、内置 Rime+OpenCC 中文拼音输入法）。

### 构建与 ELF 校验（复制即用）

**Go（纯 Go，禁用 CGO；推荐 Go 1.26.4+）**：
```bash
# Linux/WSL
GOOS=linux GOARCH=mipsle GOMIPS=hardfloat CGO_ENABLED=0 go build -trimpath -o build/myapp .

# Windows PowerShell
$env:GOOS='linux'; $env:GOARCH='mipsle'; $env:GOMIPS='hardfloat'; $env:CGO_ENABLED='0'; go build -trimpath -o build\myapp .
```
> 位于 `App/<name>/` 的 Go 应用通过 `replace c1device => ../c1device` 复用共享库，保持 `App/` 目录相对结构；设备内存受限，推荐在 `main()` 中设置 `debug.SetMemoryLimit(16 << 20)` 与 `debug.SetGCPercent(50)`。

**C / C++（Ubuntu / WSL `gcc-mipsel-linux-gnu` / `g++-mipsel-linux-gnu`）**：
```bash
mipsel-linux-gnu-gcc -std=c11 -Os -Wall -Wextra -mips32r2 -mabi=32 -mhard-float -mfp32 -static -o build/myapp main.c
# C++ 换用 mipsel-linux-gnu-g++ -std=c++17 ... -static
```

**必跑 ELF 验收**：
```bash
mipsel-linux-gnu-readelf -h -A build/myapp
! mipsel-linux-gnu-readelf -l build/myapp | grep -q INTERP
! mipsel-linux-gnu-readelf -d build/myapp | grep -q NEEDED
```

---

## 2. 三种显示模式与像素编码速查

| 模式 | 帧大小 | 像素格式 | 通道 / 命令 | 核心要求 |
| :--- | :---: | :--- | :--- | :--- |
| **1. 黑白 1-bit** | `5624 B` | 条带主序，`1=黑, 0=白` | 内核 `/dev/epaper_lcd` + sysfs，或 `epd session` 的 `FAST_BW` | 全版本（含模拟器） |
| **2. 静态 32 灰阶** | `44992 B` | 行主序，`0=纯白..31=纯黑` | `C1ancher epd static` 或 `epd session` 的 `STATIC_GRAY32` | `2.10.0+` |
| **3. 动态 30fps 灰阶** | `44992 B` | 行主序，`0=纯白..31=纯黑` | `C1ancher epd session`：`DYN_BEGIN` → `DYN_FRAME` → `DYN_END` | `2.10.0+`（`2.10.1+` 免带响应表） |

### 精确像素编码（零歧义）

- **1-bit `Frame`（5624 字节 = 19 条带 × 296 列）**：
  - `offset = (y / 8) * 296 + x`（`0 <= x < 296, 0 <= y < 152`）
  - `mask = 0x80 >> (y & 7)`（MSB bit 7 在条带顶部 `y%8==0`，LSB bit 0 在底部 `y%8==7`）
  - **`1` = 黑，`0` = 白**（全白=`0x00`，全黑=`0xff`）。
- **32 灰阶 `Gray32Frame`（44992 字节 = 296 × 152）**：
  - `offset = y * 296 + x`
  - 取值严格限定 **`0..31`**（`0`=纯白，`31`=纯黑；`>31` 会报错 `-EIO`）。
  - 8-bit 亮度（`255=白..0=黑`）换算：`rank = ((255 - lum) * 31 + 127) / 255`。

### 内核 `/dev/epaper_lcd` 严格写入顺序

- 设备：`/dev/epaper_lcd`
- sysfs：`/sys/devices/platform/e0266a128/epaper/fast_refresh_only` 与 `/sys/devices/platform/e0266a128/epaper/refresh`
- **全刷（首帧 / 清残影 / 灰阶切回黑白首帧）**：先写 `fast_refresh_only="0"` → 再写 `refresh="1"` → 最后写 `5624` 字节到 `/dev/epaper_lcd`（**切勿**全刷后立刻覆盖 `fast_refresh_only="1"`）。
- **快刷**：写 `fast_refresh_only="1"` → 写 `5624` 字节到 `/dev/epaper_lcd`。

### `C1ancher epd session` 协议速查（小端 LE，同步一问一答）

- 启动命令：`/usr/data/c1/bin/C1ancher epd session [--lease-fd N] [--response-table PATH] [--idle-timeout-ms 2000]`
  - `2.10.1+` **可省略 `--response-table`**，首次 `DYN_BEGIN` 自动加载内置并释放到 `/storage/c1/share/c1epd/pixel_response.bin`（缺失/损坏自愈）。
- **请求头 16B**：`"C1E1"`(4B) + `op`(u16) + `flags`(u16) + `arg0`(u32) + `payload_len`(u32) + `payload`
- **响应头 8B**：`"C1R1"`(4B) + `status`(i32，`0` 成功，负值为 `-EINVAL`/`-EIO`/`-ENOSYS`)
- **Opcode**：
  - `1 STATIC_GRAY32`：`flags` bit `0..1` 清屏（`0=native`, `1=fast`, `2=none`），bit `2`=`has_region`；`payload` 为 `44992B`（带 region 时末尾追加 8B `u16 LE x0,y0,x1,y1`）。
  - `2 FAST_BW`：`flags` bit `0`=`force_initial_white`；`payload` 为 `5624B` 1-bit 帧。
  - `3 DYN_BEGIN`：`flags` bit `0`=`native_clear`；`payload` 0B。
  - `4 DYN_FRAME`：`arg0`=`target_delay_us`（`0`=内置 30fps 节拍）；`payload` 为 `44992B`。
  - `5 DYN_END`：关闭高压进深睡（暂停画面务必调用，再补一帧 `STATIC_GRAY32`）。
  - `6 PING`：握手/心跳。
  - `7 HANDOFF`：安全深睡、重置 sysfs 并退出会话进程。

### Go 最小显示代码（`App/c1device`）

```go
platform, err := c1device.OpenPlatform()
if err != nil { return err }
defer platform.Close()
defer c1device.ReturnToDesktop()

// 1) 探测灰阶能力并回退旧核心
if gp, ok := platform.(c1device.Gray32Platform); ok && gp.SupportsGray32() {
    _ = gp.DrawGray32(canvas.Gray32Frame(), c1device.GrayOptions{Clear: c1device.GrayClearNative})
} else {
    _ = platform.Draw(canvas.Frame(128), true) // true=全刷, false=快刷
}

// 2) 高刷/混合会话（仅 linux && mipsle）
sess, err := c1device.OpenEPDSession(c1device.EPDSessionOptions{IdleTimeoutMs: 2000})
if err == nil {
    defer sess.Close() // 自动发 HANDOFF
    _ = sess.DrawFastBW(menuFrame, true)
    if err := sess.BeginDynamic(true); err == nil {
        _ = sess.DrawDynamicFrame(grayFrame, 0)
        _ = sess.EndDynamic()
    }
}
```

### C / C++ 降级与交还规则（关键步骤）

1. **探测**：先 `fork/exec` 运行 `C1ancher epd probe`，仅当退出码 `0` 且输出含 `supported=1` 才启用 `epd session`，否则回退 `/dev/epaper_lcd`。
2. **租约透传**：读取 `getenv("C1_APP_LEASE_FD")`，`dup` 到 fd `3`（清除 `FD_CLOEXEC`），传 `--lease-fd 3` 给 `C1ancher epd`；**不传会导致与父进程租约死锁**。
3. **退出交还**：发送 `HANDOFF` 并 `waitpid`；直接用 `/dev/epaper_lcd` 时退出写回 `fast_refresh_only="0"`（若用过灰阶再写 `refresh="1"`）。完整 C++ 参考见 [`App/cardenza-synth/src/c1_epd.cpp`](../App/cardenza-synth/src/c1_epd.cpp)。

---

## 3. 内置中文输入法速查（`/run/c1-ime/socket`）

`C1ancher 2.10.0+` 内置托管 `c1-ime-service`（`AF_UNIX` `SOCK_SEQPACKET`，Wire v1，默认 `/run/c1-ime/socket`，可用 `C1_IME_SOCKET` 覆盖；用户词库在 `/storage/c1/ime`）。

### Go 最小接入（`App/c1device`，零 CGO）

```go
var ime *c1device.IMEClient
// 仅在非密码文本输入框获得焦点时打开
if c1device.IMESupported() {
    if c, err := c1device.OpenIME(); err == nil {
        if _, err := c.SetChinese(true); err == nil {
            ime = c
        } else {
            _ = c.Close()
        }
    }
}
defer func() { if ime != nil { _ = ime.Close() } }()

// 事件循环中转发按键：
if ime != nil {
    resp, mapped, err := ime.SendEvent(ev)
    if err != nil {
        ime = nil // 已 fail-closed 关闭；切勿把本次按键当普通按键重放！
    } else if mapped {
        if resp.Commit != "" { text += resp.Commit }
        if resp.LimitReached() && resp.Ready() && resp.Consumed() {
            // 128 步上限：保持连接，保留 resp.Preedit / resp.Candidates，提示用户选词/退格/取消
        }
        // 使用 resp.Preedit 与 resp.Candidates（最多 5 项）绘制候选条
        // 未消费 (!resp.Consumed()) 再按普通键处理
    }
}
```

### C / C++ 最小接入（纯 C17，零 Rime 依赖）

编译链接 `term-ime/integration/c1_ime_client.c`，包含 `term-ime/integration/c1_ime_client.h`：
```c
struct c1_ime_client ime = C1_IME_CLIENT_INIT;
if (c1_ime_connect(&ime, NULL) == 0) {
    struct c1_ime_request req = {C1_IME_OP_STATUS, 0, 0, 0};
    struct c1_ime_response res;
    if (c1_ime_send(&ime, &req) == 1) {
        struct pollfd pfd = {c1_ime_client_fd(&ime), POLLIN, 0};
        if (poll(&pfd, 1, 2000) == 1 && c1_ime_receive(&ime, &res) == 1 && (res.flags & C1_IME_READY)) {
            /* 随后发 C1_IME_OP_MODE(C1_IME_MODE_CHINESE)、C1_IME_OP_KEY、C1_IME_OP_SELECT 等 */
        }
    }
    c1_ime_close(&ime);
}
```

### 输入法四条强制红线

1. **单焦点独占**：服务同时只服务一个客户端，新连接会踢掉旧连接；**只在输入框聚焦时连接**，失焦/切页/退出立即 `Close()`。
2. **密码框旁路**：密码输入场景**不要连接输入法**；若已连接必须先发 `SetPassword(true)` / `C1_IME_OP_PURPOSE(PASSWORD)` 并等回包确认。
3. **Fail-Closed**：超时或传输报错时，**禁止**把在途按键重放为普通应用按键（服务端可能已提交），应清候选条、关闭连接并回退英文。
4. **128 步组字上限**：收到 `IMEStatusLimit`（`C1_IME_STATUS_LIMIT`）且带 `Ready | Consumed` 时**不要断连**，保留现有预编辑和候选词，引导用户选词、退格或取消。

---

## 4. 按键、音频、存储目录与启动模式

### 实体按键与 evdev

- 设备节点：`/dev/input/event0`（矩阵键盘，可 `EVIOCGRAB`）与 `/dev/input/event1`（`gpio_keys`，含电源键，**严禁 `EVIOCGRAB`**，应用须忽略 `KEY_POWER`/`KEY_WAKEUP`）。
- 仅处理 `type == EV_KEY (1)` 且 `value == 1`（按下）或 `2`（长按重复）；Go 应用直接消费 `platform.Events()`。
- 常用键码（`App/c1device/keymap.go`）：
  - 方向：`103`=Up，`108`=Down，`105`=Left，`106`=Right
  - 功能：`28`/`352`=OK，`102`/`143`/`158`=Back，`25`=Pause，`114`=VolumeDown，`115`=VolumeUp
  - 字母/编辑：`16..24`=`q..o`，`44`=`z`，`47`=`v`，`52`=`.`，`14`/`111`=`\b`（退格/删除），`2..11`=`1..0`

### 音频输出与音量

- 系统内置 ALSA 工具 `/usr/bin/aplay`、`/usr/bin/arecord`、`/usr/bin/amixer` 及 `/usr/bin/ffplay`：
  - 播放媒体文件可调用 `/usr/bin/ffplay`（见 `App/music-player/player.go`）；
  - 实时合成音频可通过管道向 `/usr/bin/aplay -q -f S16_LE ...` 喂 PCM（见 `App/cardenza-synth/src/c1_audio.cpp`）；
  - 调节硬件音量：`/usr/bin/amixer -q cset "numid=1,iface=MIXER,name=DAC Playback Volume" <val>`。
- **硬件提示**：板载 0.5W 小扬声器在 PCM 幅度超过约 `16000` 时容易削波失真，合成器/音效建议限制峰值电平。

### `/storage` 约定目录

- 用户个人媒体：`/storage/mtp/Book`、`/storage/mtp/Music`、`/storage/mtp/Pic`（含锁屏壁纸 `wallpaper.raw` `5624B` 与 `2.10.2+` 伴生 32 灰阶待机图 `wallpaper.gray32` `45032B`，格式 `"C1GW01"+u16(1)+sha256(wallpaper.raw)+44992B`，详见 [`docs/display-sdk.md`](display-sdk.md) 第 10 节）、`/storage/mtp/Video`（不随应用包分发）。
- 系统共享数据：`/storage/c1/share/c1epd/pixel_response.bin`（EPD 响应表）、`/storage/c1/ime`（输入法用户词库）。
- 写入 `/storage` 前，Go 应用应调用 `c1device.RequireStoragePath(path)` 校验 `/storage` 独立挂载点，避免分区未挂载时误写进根分区 `/usr/data`。

### 启动模式（`direct` vs `terminal`）与发布红线

- **`direct` 模式**：图形/全屏应用，由 `c1pkg launch` 持有屏幕独占租约并导出 `C1_APP_LEASE_FD`，应用直接驱动屏幕与 evdev。
- **`terminal` 模式**：在桌面内置 `TERMINAL` PTY 中运行的标准终端程序（仅用 `stdin`/`stdout`），**零代码改动即可按 `Shift+Space` 使用内置中文输入法**；不导出 `C1_APP_LEASE_FD`。
- **打包限制**（`docs/publishing.md`）：单文件 `<= 16 MiB`，总 payload `<= 64 MiB`，最多 `1024` 个文件，压缩包 `<= 32 MiB`；路径禁止空格、`..`、绝对路径或符号链接；切勿打包个人数据、字体无授权文件或发布令牌。
- **先在 PC 模拟器验证**：`simulator/` 下运行 `python3 start.py --binary /path/to/app [--resources /path/to/assets]`（终端程序在模拟器 TERMINAL 内运行）；硬件灰阶、音频与功耗仍需实机验证。

---

## 5. AI 开发禁止清单（Don'ts）

1. **禁止直接 `open("/dev/mem")` 或自行操作 GPIO 寄存器**：所有 32 灰阶与动态高刷必须走 `C1ancher epd`，否则绕过内核白名单、租约锁与防烧屏看门狗。
2. **禁止调用 `C1ancher epd` 时漏传 `C1_APP_LEASE_FD`**：在 `direct` 模式下不通过 `--lease-fd` 透传继承的租约会导致子进程自锁失败。
3. **禁止对 `/dev/input/event1` 执行 `EVIOCGRAB`**：会抢占系统电源键导致无法锁屏或关机。
4. **禁止在内核全刷后立刻覆盖 `fast_refresh_only="1"`**：内核 `disp_proc` 异步执行，必须先写 `fast_refresh_only=0` 和 `refresh=1` 再写 `/dev/epaper_lcd`。
5. **禁止在动态模式下画面静止时长期保持 HV ON**：静止或暂停时务必发 `DYN_END`（可补一帧 `STATIC_GRAY32` 定格）。
6. **禁止向 32 灰阶通道传入 `> 31` 的像素值**或把 1-bit `Frame` 当行主序/把白设为 `1`（正确：`offset=(y/8)*296+x`, `mask=0x80>>(y&7)`, `1=黑, 0=白`）。
7. **禁止在密码框连接中文输入法**，禁止在失焦/退出后不关闭 IME 连接，禁止在 IME 报错/超时后重放在途按键。
8. **禁止使用动态链接或非 MIPS32r2 o32 hard-float 产物**：设备无标准 glibc 动态环境，上传前必须验证无 `INTERP` / `NEEDED`。
9. **禁止在应用中修改系统核心、启动脚本、签名公钥或其他应用数据**。
