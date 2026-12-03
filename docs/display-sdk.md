# C1-Slim 显示开发手册（1-bit 黑白 / 静态 32 灰阶 / 动态 30fps 灰阶）

本文档面向 C1-Slim / MP-D261 第三方应用开发者，完整说明 `296×152` 电子纸屏幕的**三种显示模式**、像素帧内存布局、`C1ancher epd` CLI 与 `C1E1`/`C1R1` 二进制会话协议、租约透传与硬件安全机制，以及 Go / C++ 接入示例。

> 所有硬件直驱（静态 32 灰阶、快速差分黑白、动态 30fps 灰阶）均统一收口在系统核心 `/usr/data/c1/bin/C1ancher`（可通过环境变量 `C1_EPD_BIN` 覆盖）内。**第三方应用严禁直接操作 `/dev/mem` 或 GPIO 寄存器**，应始终通过内核 `/dev/epaper_lcd` 或 `C1ancher epd` 子进程访问屏幕。

---

## 1. 三种显示模式总览

| 维度 | 模式 1：黑白 1-bit | 模式 2：静态 32 灰阶 | 模式 3：动态 30fps 32 灰阶 |
| :--- | :--- | :--- | :--- |
| 分辨率 | `296 × 152` | `296 × 152` | `296 × 152` |
| 单帧大小 | `5624` 字节 | `44992` 字节 | `44992` 字节 |
| 色彩/阶调 | 1-bit（`1=黑`，`0=白`） | 32 级灰阶（`0=纯白` .. `31=纯黑`） | 32 级灰阶（`0=纯白` .. `31=纯黑`） |
| 驱动通道 | 内核 `/dev/epaper_lcd` + sysfs，或 `epd session` 内 `FAST_BW` | `C1ancher epd static` 或 `epd session` (`STATIC_GRAY32`) | `C1ancher epd session` (`DYN_BEGIN` → `DYN_FRAME` → `DYN_END`) |
| 最低核心版本 | 全版本（含旧版与模拟器） | `C1ancher 2.10.0+` | `C1ancher 2.10.0+`（`2.10.1+` 内置响应表开箱即用） |
| 典型场景 | 文本阅读、菜单、列表、低功耗 UI、旧核心回退 | 图片浏览、高清封面、视频暂停定格、局部灰阶控件 | 视频播放（`.c1v`）、动画、示波器/频谱、高帧率交互 |
| 依赖响应表 | 否 | 否 | 是（`C1RESP01`，`2.10.1+` 自动预置至 `/storage/c1/share/c1epd/pixel_response.bin`） |

---

## 2. 精确像素布局与位序

### 2.1 黑白 1-bit 帧 `Frame`（`5624` 字节）

内核 `/dev/epaper_lcd` 与 `C1ancher epd session` 的 `FAST_BW` 共用完全相同的 1-bit 帧格式：

- **尺寸**：`296 × (152 / 8) = 296 × 19 = 5624` 字节。
- **排布方式**：**水平 8 行条带（Strip / Page）主序**。整屏在纵向分为 `19` 个条带（`strip = y / 8`，范围 `0..18`）；每个条带内部按水平列 `x = 0..295` 连续存放 `296` 字节，每个字节表示 `(x, strip*8 .. strip*8+7)` 这纵向 8 个像素。
- **字节偏移**：
  ```c
  size_t offset = (size_t)(y / 8) * 296 + x;   // 0 <= x < 296, 0 <= y < 152
  ```
- **位序（MSB 在上）**：
  ```c
  uint8_t mask = (uint8_t)(0x80u >> (y & 7));  // 等价于 1u << (7 - (y % 8))
  ```
  其中 bit 7 (`0x80`) 对应条带最上方像素 `y % 8 == 0`，bit 0 (`0x01`) 对应条带最下方像素 `y % 8 == 7`。
- **黑白极性**：**`1` = 黑色，`0` = 白色**。全白帧为全 `0x00`，全黑帧为全 `0xff`。

```c
// C 语言写点示例（与 C1ancher/src/display/frame.c 一致）
static inline void set_bw_pixel(uint8_t frame[5624], unsigned x, unsigned y, bool black) {
    if (x >= 296u || y >= 152u) return;
    size_t offset = (size_t)(y / 8u) * 296u + x;
    uint8_t mask = (uint8_t)(0x80u >> (y & 7u));
    if (black) frame[offset] |= mask;
    else       frame[offset] &= (uint8_t)~mask;
}
```

### 2.2 32 灰阶帧 `Gray32Frame`（`44992` 字节）

`STATIC_GRAY32` 与 `DYN_FRAME` 共用完全相同的 32 灰阶帧格式：

- **尺寸**：`296 × 152 = 44992` 字节（每像素 1 字节）。
- **排布方式**：**标准行主序（Row-Major）**。
  ```c
  size_t offset = (size_t)y * 296 + x;         // 0 <= x < 296, 0 <= y < 152
  ```
- **取值范围**：**`0` = 纯白，`31` = 纯黑**，仅允许 `0..31`。**任意像素值大于 `31` 会被引擎拒绝并返回错误（`-EIO`）**。
- **8-bit 亮度（`255=白 .. 0=黑`）推荐量化公式**（与 `App/c1device/text.go` 一致）：
  ```c
  uint8_t rank = (uint8_t)(((255 - lum) * 31 + 127) / 255);
  ```

---

## 3. 模式 1：黑白 1-bit 显示

### 3.1 内核 `/dev/epaper_lcd` 通道（全版本兼容）

设备与控制节点路径：
- 帧缓冲设备：`/dev/epaper_lcd`
- 慢速全刷触发：`/sys/devices/platform/e0266a128/epaper/refresh`
- 仅快刷开关：`/sys/devices/platform/e0266a128/epaper/fast_refresh_only`

**严格写入顺序（必须遵守）**：
1. **需要全刷（首帧、切页清残影、从灰阶切回黑白）**：
   - 先向 `fast_refresh_only` 写入 `"0"`；
   - 再向 `refresh` 写入 `"1"`；
   - 最后向 `/dev/epaper_lcd` 写入完整的 `5624` 字节帧。
   > **注意**：内核 `disp_proc` 工作队列是异步执行刷屏的，提交全刷后**切勿**立刻将 `fast_refresh_only` 改回 `"1"`，否则会打断本次全刷的慢速清残影波形。
2. **需要快刷（增量 UI 更新）**：
   - 向 `fast_refresh_only` 写入 `"1"`；
   - 再向 `/dev/epaper_lcd` 写入 `5624` 字节帧。
   - （若保持 `fast_refresh_only="0"` 且不再写 `refresh="1"`，内核驱动也会对后续帧自动执行快刷，并在累计约 30 帧后自动插入一次全刷。）
3. **重复帧跳过**：如果新帧与上一帧字节完全相同，应跳过写入以避免无意义的刷屏耗电。

### 3.2 `epd session` 内差分快刷 `FAST_BW`

在已开启 `C1ancher epd session` 的应用（如视频播放器菜单、合成器界面）中，可直接发送 `FAST_BW`（opcode `2`）绘制 1-bit UI，无需关闭会话退回内核驱动：
- 引擎缓存上一帧 `ui_last`，仅对发生变化的像素（白→黑 / 黑→白）施加差分脉冲；
- 当 `flags` bit 0 (`force_initial_white`) 为 `1` 或首次调用时，会先执行 12 次快速清白脉冲建立干净基准；
- 帧内容与 `ui_last` 相同且 `force_initial_white == 0` 时直接返回成功，零总线耗时；
- 如当前处于动态模式，收到 `FAST_BW` 会自动先结束动态会话（下高压）。

---

## 4. 模式 2：静态 32 灰阶显示

静态 32 灰阶通过多阶段电压/脉宽波形精确沉积墨水粒子，适合高对比度静态图片与高清界面。

### 4.1 三种清屏策略（`clear_mode`）

| 名称（CLI） | 协议值（`flags & 3`） | Go 常量 | 行为与适用场景 |
| :--- | :---: | :--- | :--- |
| `native` | `0` | `GrayClearNative` | 先执行原厂慢速全刷（`0xf7`）彻底消除残影，再绘制 32 灰阶。画质最干净，适合首屏/大图切换。 |
| `fast` | `1` | `GrayClearFastWhite` | 执行 12 脉冲快速清白（无黑闪），再绘制 32 灰阶。若同时指定了 `region`，则**仅清白该局部矩形**，适合翻页或局部更新。 |
| `none` | `2` | `GrayClearNone` | 不清屏直接叠加灰阶脉冲。仅适用于背景已确认纯白的局部叠加，否则会产生重影。 |

### 4.2 局部刷新区域（`region`）

- 坐标为半开区间 `[x0, x1) × [y0, y1)`，必须满足 `0 <= x0 < x1 <= 296` 且 `0 <= y0 < y1 <= 152`。
- 无论是否指定 `region`，输入的 `Gray32Frame` **始终是完整的 `44992` 字节整屏数组**，引擎只会读取并驱动 `region` 范围内的像素。
- 搭配 `clear_mode = fast` 时，仅清白并重绘 `region` 区域，区域外画面保持不动。

### 4.3 一次性 `static` vs 常驻 `session`

- **一次性 `C1ancher epd static`**：每次调用都经历 `fork/exec` → 硬件初始化 → 渲染 → 深睡退出。适合低频看图场景（如 `App/pic`，可通过 `c1device.Gray32Platform.DrawGray32` 直接调用）。
- **常驻 `C1ancher epd session`**：一次建连、复用进程与总线状态，且可在同一会话内自由切换 `STATIC_GRAY32`、`FAST_BW` 与动态模式。适合频繁翻页或混合模式应用。

---

## 5. 模式 3：动态 30fps 32 灰阶流式模式

动态模式在高压保持（HV ON）状态下，结合每像素的历史状态与激励衰减模型查询 `C1RESP01` 像素物理响应表，在约 `30 fps` 下连续驱动 32 灰阶画面（实机测试约 `29.8 fps`）。

### 5.1 生命周期

1. 发送 `DYN_BEGIN`（opcode `3`）：
   - `flags & 1 == 1` 时先执行一次原厂全刷（`0xf7`），再执行快速清白并开启面板高压；`flags & 1 == 0` 时直接快速清白并上高压。
   - 记录基准时间戳 `dynamic_start_us`，清零像素状态缓冲。
2. 循环发送 `DYN_FRAME`（opcode `4`）：
   - 每次发送 `44992` 字节 `Gray32Frame`。
   - `arg0` 为目标提交时刻相对于 `dynamic_start_us` 的微秒偏移：
     - 传 `0`（推荐）：由引擎按内置 30fps 节拍自动等待（`dynamic_start_us + scans * 1000000 / 30 + 40000`）；
     - 传正整数 `us`：引擎等待到 `dynamic_start_us + us` 后触发扫描。
   - **暂停/切图建议**：用户暂停视频时，不要空转维持动态高压，应发送 `DYN_END` 关闭高压，再用 `STATIC_GRAY32`（`clear=fast`）渲染一帧高清静态定格画面（参考 `App/c1video/main.go`）。
3. 发送 `DYN_END`（opcode `5`）：
   - 等待当前扫描完成，安全关闭面板高压（`0x03`）并进入深睡（`0x10 0x01`）。

### 5.2 `C1RESP01` 像素响应表与 2.10.1 自动预置

动态模式依赖 `C1RESP01` 格式的像素物理响应表：

- **默认共享路径**：`/storage/c1/share/c1epd/pixel_response.bin`
- **文件结构**（总长固定 `2,099,248` 字节 ≈ `2.0 MiB`）：
  - `0..7`（8B）：Magic `"C1RESP01"`
  - `8..11`（uint32 LE）：版本号 `1`
  - `12..15`（uint32 LE）：载荷长度 `2099200`（`32 × 32800 × sizeof(uint16_t)`）
  - `16..47`（32B）：载荷的 SHA-256 摘要
  - `48..2099247`（2,099,200B）：`uint16_t[32][32800]` 响应查找表
- **2.10.1 开箱即用机制**：
  - `C1ancher 2.10.1` 已将压缩后的响应表内嵌于主程序 `.rodata`，桌面启动完成首帧后自动校验解压并原子发布至 `/storage/c1/share/c1epd/pixel_response.bin`（热启动仅校验 48B 头部，零额外常驻内存）。
  - 启动 `C1ancher epd session` 时**可省略 `--response-table`**：静态灰阶与 `FAST_BW` 零开销不加载响应表；首次收到 `DYN_BEGIN` 时会话自动加载默认路径，若文件缺失或内容损坏会自动从内置副本重建自愈。
  - 若需要兼容尚未升级到 `2.10.1` 的 `2.10.0` 设备，应用也可选择先检查本地/默认路径，找不到时再省略参数交由核心自动加载。

### 5.3 空闲超时与高压安全保护

- 在动态模式下，若超过 `--idle-timeout-ms`（默认 `2000` ms，最小允许 `200` ms）未收到新的请求，会话循环会自动调用 `c1_epd_dynamic_end()` 关闭高压并让屏幕进入深睡（之后若继续发送 `DYN_FRAME` 会返回 `-EINVAL`，需重新 `DYN_BEGIN`）。
- 切勿依赖超时下电作为正常退出手段；画面静止或切回菜单时应主动发送 `DYN_END`。

---

## 6. `C1ancher epd` CLI 参考

默认可执行路径：`/usr/data/c1/bin/C1ancher`（环境变量 `C1_EPD_BIN` 可覆盖）。

### 6.1 `C1ancher epd probe [--diag]`

只读探测当前设备与内核是否支持硬件灰阶/高刷直驱（校验 `/dev/mem` 可读性、内核代码段 FNV-1a 指纹白名单、GPIO 复用与方向寄存器）。

- **退出码**：`0` = 支持；`1` = 不支持（应安全退回内核黑白通道）；`2` = 参数错误。
- **标准输出**：
  ```text
  C1EPD-PROBE 1 supported=1 profile=e0266a128-5.10.186-v1 reason=ok
  ```
- 带 `--diag` 时额外输出第二行诊断信息（包含 `resp_embedded=1` 标识 `2.10.1+` 内置响应表）：
  ```text
  C1EPD-DIAG mem=1 hash=0x74e18da6 match=1 mux_ok=1 r10=... r20=... r30=... active=0 busy=1 resp_embedded=1 uname="5.10.186 ..."
  ```

### 6.2 `C1ancher epd prepare [--path PATH] [--verify]`

手动从 `C1ancher` 内嵌响应表预置、校验或修复 `pixel_response.bin`（`2.10.1+` 新增）。

- `--path PATH`：输出路径，默认 `/storage/c1/share/c1epd/pixel_response.bin`（路径以 `/storage/` 开头时强制校验 `/storage` 已独立挂载）。
- `--verify`：强制对已存在文件执行全量 2 MiB 正文 SHA-256 校验，损坏时自动重解修复。
- 成功输出 `path=...` 与 `digest=<64位十六进制SHA-256>`，退出码 `0`。

### 6.3 `C1ancher epd static [选项]`

从 `stdin` 读取 `44992` 字节 `Gray32Frame`，执行一次静态 32 灰阶绘制后安全深睡并退出。

```text
C1ancher epd static [--lease-fd N] [--clear native|fast|none] [--region x0,y0,x1,y1]
```

- `--lease-fd N`：从父进程继承的外部应用租约 fd（见第 8 节）。
- `--clear`：`native`（默认）、`fast` 或 `none`。
- `--region x0,y0,x1,y1`：可选局部刷新矩形（半开区间）。

### 6.4 `C1ancher epd session [选项]`

启动常驻二进制会话进程，通过 `stdin` 接收 `C1E1` 请求、通过 `stdout` 返回 `C1R1` 响应。

```text
C1ancher epd session [--lease-fd N] [--response-table PATH] [--idle-timeout-ms MS]
```

- `--lease-fd N`：继承的外部应用租约 fd。
- `--response-table PATH`：可选响应表路径；省略时在首次 `DYN_BEGIN` 自动加载内置/默认路径。
- `--idle-timeout-ms MS`：动态模式空闲自动关高压超时，默认 `2000`，最小 `200`。

---

## 7. `C1E1` / `C1R1` 二进制会话协议规范

所有整数字段均采用 **小端字节序（Little-Endian）**，严格一问一答（同步请求-响应）。

### 7.1 请求头（16 字节）+ 可选负载

| 字节偏移 | 长度 | 类型 | 字段名 | 说明 |
| :---: | :---: | :--- | :--- | :--- |
| `0..3` | 4 | ASCII | `magic` | 固定 `"C1E1"` |
| `4..5` | 2 | `uint16 LE` | `op` | 操作码 `1..7` |
| `6..7` | 2 | `uint16 LE` | `flags` | 操作标志位（见下表） |
| `8..11` | 4 | `uint32 LE` | `arg0` | 操作参数（仅 `DYN_FRAME` 使用，其余填 `0`） |
| `12..15` | 4 | `uint32 LE` | `payload_len` | 紧随头部的负载字节数（最大 `45008`） |
| `16..` | `payload_len` | `bytes` | `payload` | 负载数据 |

### 7.2 响应头（8 字节）

| 字节偏移 | 长度 | 类型 | 字段名 | 说明 |
| :---: | :---: | :--- | :--- | :--- |
| `0..3` | 4 | ASCII | `magic` | 固定 `"C1R1"` |
| `4..7` | 4 | `int32 LE` | `status` | `0` 成功；负数为负 Linux errno（见 7.4） |

### 7.3 全部 7 个 Opcode 定义

| `op` | 名称 | `flags` 位定义 | `arg0` | `payload_len` 与负载格式 | 行为与说明 |
| :---: | :--- | :--- | :--- | :--- | :--- |
| `1` | `STATIC_GRAY32` | bit `0..1`：`0=native`, `1=fast`, `2=none`<br>bit `2` (`0x04`)：`has_region` | `0` | 无 region：`44992` B (`Gray32Frame`)<br>有 region：`45000` B (`Gray32Frame` + `uint16 LE x0, y0, x1, y1`) | 若当前在动态模式会先自动 `DYN_END`；渲染静态 32 灰阶后自动关高压深睡。 |
| `2` | `FAST_BW` | bit `0` (`0x01`)：`force_initial_white` | `0` | `5624` B (1-bit `Frame`) | 若当前在动态模式会先自动 `DYN_END`；执行差分黑白快刷并深睡。 |
| `3` | `DYN_BEGIN` | bit `0` (`0x01`)：`native_clear` | `0` | `0` B | 按需加载响应表，执行清屏（`native_clear=1` 先全刷再快清白）并保持高压开启。 |
| `4` | `DYN_FRAME` | `0` | `target_delay_us`（`0`=自动 30fps） | `44992` B (`Gray32Frame`) | 必须已调用 `DYN_BEGIN`；计算单步驱动并按节拍触发扫描。 |
| `5` | `DYN_END` | `0` | `0` | `0` B | 结束动态会话，关闭高压并让屏幕进入深睡。 |
| `6` | `PING` | `0` | `0` | `0` B | 建连握手与存活探测，固定返回 `status = 0`。 |
| `7` | `HANDOFF` | `0` | `0` | `0` B | 结束动态会话（若活跃），回复 `0` 后安全深睡、重置 sysfs 并退出子进程。 |

### 7.4 响应状态码（`status`）

- `0`：成功。
- `-EINVAL`（Linux MIPS 上为 `-22`）：非法 `payload_len`、无效 `clear_mode`、未 `DYN_BEGIN` 即发 `DYN_FRAME`、无可用响应表，或 `payload_len > 45008`（超限时会话随后断开）。
- `-EIO`（Linux MIPS 上为 `-5`）：像素值越界（`> 31`）、`region` 坐标越界、面板通信/超时失败或收到终止信号中断。
- `-ENOSYS`（Linux MIPS 上为 `-89` on MIPS）：未知 `op`。

> 协议中若收到 `EOF`（父进程关闭 `stdin`），会话同样会安全结束动态模式、深睡重置并正常退出；但推荐先发送 `HANDOFF` 并等待回复再关闭管道，确保硬件交还完成。

---

## 8. 租约透传、旧核心降级与硬件安全

### 8.1 `C1_APP_LEASE_FD` 与 `--lease-fd` 租约透传

当用户从桌面或 `c1pkg launch` 启动一个 `direct` 模式应用时，`c1pkg` 会：
1. 获取 `/dev/shm/c1ancher-external-app.lock` 上的独占 `flock(LOCK_EX)`，阻止桌面核心在应用运行期间写屏；
2. 保持该 fd 可被子进程继承，并设置环境变量 `C1_APP_LEASE_FD=<fd>`。

如果应用再拉起 `C1ancher epd static|session` 且**未传 `--lease-fd`**，子进程会尝试重新获取独占锁，从而被父进程自己持有的锁阻塞失败。因此：
- **必须**读取 `C1_APP_LEASE_FD`，将该 fd `dup` 到子进程可继承的描述符（如 fd `3`，且清除 `FD_CLOEXEC`），并在参数中传入 `--lease-fd 3`。
- `C1ancher epd` 启动时会严格验证该 fd 的 inode、权限（`0600`、当前 euid、硬链接数 1）和 `flock` 锁所有权，通过后直接复用租约，退出时不会误关闭父进程的租约。
- 若通过 ADB 命令行脱离 `c1pkg` 独立运行调试（无 `C1_APP_LEASE_FD`），可省略 `--lease-fd` 让 `C1ancher epd` 自行申请与释放租约，或由应用自行锁住 `/dev/shm/c1ancher-external-app.lock` 后透传（参考 `App/cardenza-synth/src/c1_epd.cpp`）。

### 8.2 看门狗与防烧屏保护

`C1ancher epd` 内部在打开硬件后会 `fork()` 一个独立的看门狗子进程，通过管道监控渲染主进程心跳：
- 渲染与空闲等待期间主进程持续喂心跳；
- 如果主进程卡死超过 **8 秒**未发送心跳，或进程异常崩溃 / 被 `SIGKILL` 杀死导致管道 `POLLHUP`，看门狗会立即强杀失控主进程并执行**紧急安全深睡**：等待 `BUSY` 结束 → 若高压仍开启则发送 `0x3c 0x80` / `0x22 0x03` / `0x20` 下高压 → 发送 `0x10 0x01` 进入深睡 → 写回 `fast_refresh_only=0` 与 `refresh=1`。
- 由此避免电子纸面板高压常驻导致烧屏或屏幕挂死。

### 8.3 旧核心 / 未匹配内核降级

- 启动时应先运行 `C1ancher epd probe`（Go 应用直接调 `gp.SupportsGray32()`），检查退出码为 `0` 且输出含 `supported=1`。
- 若设备运行旧版核心（`< 2.10.0`）、在 PC 模拟器中运行或内核指纹未命中白名单，`probe` 会返回非零；应用应自动降级到内核 `/dev/epaper_lcd` 1-bit 黑白通道（如 `App/pic`、`App/cardenza-synth` 的做法），或在纯灰阶视频应用中展示友好提示并允许按 `Back` 退出（如 `App/c1video`）。

### 8.4 退出时交还控制权

1. 若持有 `EPDSession`：先退出动态模式（若活跃），发送 `HANDOFF` 等待 `C1R1` 回复后关闭管道并 `waitpid` 等待子进程退出。
2. 若直接使用内核 `/dev/epaper_lcd`：退出前写回 `/sys/devices/platform/e0266a128/epaper/fast_refresh_only` 为 `"0"`；若运行期间曾调用过任何灰阶直驱，再向 `/sys/devices/platform/e0266a128/epaper/refresh` 写入 `"1"`（`C1ancher epd` 的 `HANDOFF`/退出清理以及 `c1device.Platform.Close()` 均会自动完成这一步）。
3. 若曾在灰阶绘制之后、退出之前切回内核 `/dev/epaper_lcd` 绘黑白帧，**第一帧黑白帧必须走全刷**以重新同步 `0x24`/`0x26` 寄存器平面（`c1device.DrawGray32()` 会自动标记 `ready = false` 触发下次全刷）。

---

## 9. 接入代码示例

### 9.1 Go 应用（`App/c1device`）

同级 `App/` 目录下的 Go 应用通过 `replace c1device => ../c1device` 直接复用设备库，库内已自动处理 `C1_APP_LEASE_FD` 透传、内核全刷顺序、跨模式平面同步与退出恢复。

#### 示例 A：黑白 + 静态 32 灰阶（自动回退旧核心）

```go
platform, err := c1device.OpenPlatform()
if err != nil {
	return err
}
defer platform.Close()
defer c1device.ReturnToDesktop()

canvas := c1device.NewCanvas()
canvas.DrawImageGray(img, image.Rect(0, 0, c1device.DisplayWidth, c1device.DisplayHeight))

if gp, ok := platform.(c1device.Gray32Platform); ok && gp.SupportsGray32() {
	// 硬件静态 32 灰阶（可选 GrayClearNative / GrayClearFastWhite / GrayClearNone 与 Region）
	if err := gp.DrawGray32(canvas.Gray32Frame(), c1device.GrayOptions{
		Clear: c1device.GrayClearNative,
	}); err == nil {
		return nil
	}
}
// 旧核心或不支持时，回退 1-bit 黑白（自动全刷）
canvas.Clear()
canvas.DrawImage(img, image.Rect(0, 0, c1device.DisplayWidth, c1device.DisplayHeight))
return platform.Draw(canvas.Frame(128), true)
```

#### 示例 B：常驻 `EPDSession`（差分黑白菜单 + 30fps 动态灰阶 + 暂停高清定格）

> 注意：`c1device.OpenEPDSession` 定义在 `//go:build linux && mipsle` 文件中，若需支持宿主机测试请按 `App/c1video/session_linux_mipsle.go` 与 `session_stub.go` 拆分构建标签。

```go
// 2.10.1+ 可留空 ResponseTablePath，动态模式启动时由核心自动加载内置响应表
session, err := c1device.OpenEPDSession(c1device.EPDSessionOptions{
	IdleTimeoutMs: 2000,
})
if err != nil {
	return err
}
defer session.Close() // 自动发送 HANDOFF 交还控制权并等待子进程退出

// 1) 菜单界面：差分快速黑白 UI（首帧 forceInitialWhite=true）
_ = session.DrawFastBW(menuFrame, true)

// 2) 进入动态 30fps 灰阶播放
if err := session.BeginDynamic(true); err != nil {
	return err
}
for _, grayFrame := range frames {
	// targetDelayUs=0 使用内置 30fps 节拍
	if err := session.DrawDynamicFrame(grayFrame, 0); err != nil {
		break
	}
}
_ = session.EndDynamic()

// 3) 暂停定格：静态 32 灰阶（fast 清白无黑闪）
_ = session.DrawStaticGray32(currentFrame, c1device.GrayOptions{
	Clear: c1device.GrayClearFastWhite,
})
```

### 9.2 C / C++ 应用（直接调用 `C1ancher epd session`）

完整的生产级参考实现见 [`App/cardenza-synth/src/c1_epd.cpp`](../App/cardenza-synth/src/c1_epd.cpp)。下面是最简化的 `C1E1`/`C1R1` 会话封装骨架：

```c
#include <errno.h>
#include <fcntl.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <sys/wait.h>
#include <unistd.h>

enum {
    EPD_OP_STATIC_GRAY32 = 1,
    EPD_OP_FAST_BW       = 2,
    EPD_OP_DYN_BEGIN     = 3,
    EPD_OP_DYN_FRAME     = 4,
    EPD_OP_DYN_END       = 5,
    EPD_OP_PING          = 6,
    EPD_OP_HANDOFF       = 7
};

static int write_all(int fd, const uint8_t *buf, size_t len) {
    size_t off = 0;
    while (off < len) {
        ssize_t n = write(fd, buf + off, len - off);
        if (n < 0 && errno == EINTR) continue;
        if (n <= 0) return -1;
        off += (size_t)n;
    }
    return 0;
}

static int read_all(int fd, uint8_t *buf, size_t len) {
    size_t off = 0;
    while (off < len) {
        ssize_t n = read(fd, buf + off, len - off);
        if (n < 0 && errno == EINTR) continue;
        if (n <= 0) return -1;
        off += (size_t)n;
    }
    return 0;
}

static int epd_rpc(int in_fd, int out_fd, uint16_t op, uint16_t flags,
                   uint32_t arg0, const uint8_t *payload, uint32_t payload_len) {
    uint8_t hdr[16] = {
        'C', '1', 'E', '1',
        (uint8_t)(op & 0xff), (uint8_t)(op >> 8),
        (uint8_t)(flags & 0xff), (uint8_t)(flags >> 8),
        (uint8_t)(arg0 & 0xff), (uint8_t)((arg0 >> 8) & 0xff),
        (uint8_t)((arg0 >> 16) & 0xff), (uint8_t)((arg0 >> 24) & 0xff),
        (uint8_t)(payload_len & 0xff), (uint8_t)((payload_len >> 8) & 0xff),
        (uint8_t)((payload_len >> 16) & 0xff), (uint8_t)((payload_len >> 24) & 0xff),
    };
    if (write_all(in_fd, hdr, sizeof(hdr)) != 0) return -1;
    if (payload_len > 0 && write_all(in_fd, payload, payload_len) != 0) return -1;

    uint8_t rep[8];
    if (read_all(out_fd, rep, sizeof(rep)) != 0) return -1;
    if (memcmp(rep, "C1R1", 4) != 0) return -1;
    int32_t status = (int32_t)((uint32_t)rep[4] | ((uint32_t)rep[5] << 8) |
                               ((uint32_t)rep[6] << 16) | ((uint32_t)rep[7] << 24));
    return status == 0 ? 0 : -1;
}

// 启动子进程并透传 C1_APP_LEASE_FD（调用前应先执行 C1ancher epd probe 校验）
static pid_t epd_session_start(int *to_child, int *from_child) {
    int in_pipe[2], out_pipe[2];
    if (pipe(in_pipe) != 0) return -1;
    if (pipe(out_pipe) != 0) { close(in_pipe[0]); close(in_pipe[1]); return -1; }

    int dup_lease = -1;
    const char *env_fd = getenv("C1_APP_LEASE_FD");
    if (env_fd && env_fd[0]) {
        int raw = atoi(env_fd);
        if (raw >= 0) dup_lease = dup(raw);
    }

    pid_t pid = fork();
    if (pid == 0) {
        dup2(in_pipe[0], STDIN_FILENO);
        dup2(out_pipe[1], STDOUT_FILENO);
        if (dup_lease >= 0) {
            if (dup_lease != 3) { dup2(dup_lease, 3); close(dup_lease); }
            int fl = fcntl(3, F_GETFD);
            if (fl >= 0) fcntl(3, F_SETFD, fl & ~FD_CLOEXEC);
        }
        close(in_pipe[0]); close(in_pipe[1]);
        close(out_pipe[0]); close(out_pipe[1]);

        const char *bin = getenv("C1_EPD_BIN");
        if (!bin || !bin[0]) bin = "/usr/data/c1/bin/C1ancher";
        if (dup_lease >= 0) {
            execl(bin, bin, "epd", "session", "--lease-fd", "3", (char *)NULL);
        } else {
            execl(bin, bin, "epd", "session", (char *)NULL);
        }
        _exit(127);
    }
    close(in_pipe[0]);
    close(out_pipe[1]);
    if (dup_lease >= 0) close(dup_lease);
    if (pid < 0) { close(in_pipe[1]); close(out_pipe[0]); return -1; }

    *to_child = in_pipe[1];
    *from_child = out_pipe[0];
    if (epd_rpc(*to_child, *from_child, EPD_OP_PING, 0, 0, NULL, 0) != 0) {
        close(*to_child); close(*from_child);
        waitpid(pid, NULL, 0);
        return -1;
    }
    return pid;
}
```

退出时务必依次执行：
```c
epd_rpc(to_child, from_child, EPD_OP_HANDOFF, 0, 0, NULL, 0);
close(to_child);
close(from_child);
waitpid(pid, NULL, 0);
```

---

## 10. 32 灰阶锁屏待机壁纸格式（`wallpaper.gray32` / `C1GW01`）

从 **`C1ancher 2.10.2`** 起，当锁屏样式为「壁纸」（`C1_LOCK_WALLPAPER`）时，核心除支持传统 1-bit `/storage/mtp/Pic/wallpaper.raw`（`5624` 字节）外，还支持同目录下的伴生 32 灰阶待机壁纸文件 **`/storage/mtp/Pic/wallpaper.gray32`**。

### 10.1 文件二进制布局（固定 `45,032` 字节）

| 字节偏移 | 长度 | 类型 | 字段名 | 说明 |
| :---: | :---: | :--- | :--- | :--- |
| `0..5` | 6 | ASCII | `magic` | 固定 `"C1GW01"` |
| `6..7` | 2 | `uint16 LE` | `version` | 固定 `1`（`0x01, 0x00`） |
| `8..39` | 32 | `bytes` | `raw_sha256` | 同目录 `wallpaper.raw`（`5624` B）的原始 32 字节 SHA-256 摘要 |
| `40..45031` | `44,992` | `uint8[]` | `ranks` | `296 × 152` 行主序 32 灰阶值（`0=纯白 .. 31=纯黑`，每字节必须 `<= 31`） |

### 10.2 一致性绑定、写入规范与降级语义

- **防错配绑定（`raw_sha256`）**：核心每次渲染锁屏壁纸时先读取 `wallpaper.raw` 并计算其 SHA-256；只有当 `wallpaper.gray32` 为普通文件（非符号链接、`st_nlink == 1`）、字节数精确等于 `45,032`、魔数/版本正确、全部像素 `<= 31` **且头内 `raw_sha256` 与当前 `wallpaper.raw` 完全一致**时才启用 32 灰阶锁屏。如果用户通过 MTP 手动覆盖了新的 `wallpaper.raw`，核心会自动忽略过时的 `wallpaper.gray32` 并回退 1-bit 显示，避免出现旧图错配。
- **应用写入规范（参考 `App/pic/wallpaper.go`）**：
  - 将普通位图（JPG/PNG/GIF）设为壁纸时，应先原子写入 `wallpaper.raw`（`0644`、`fsync`、`rename`），再计算其 SHA-256 并以同样原子流程写入 `wallpaper.gray32`，最后 `fsync` 父目录；
  - 将纯 1-bit `.raw` 设为壁纸时，应更新 `wallpaper.raw` 并安全删除已存在的普通文件 `wallpaper.gray32`；
  - 相册类应用扫描 `/storage/mtp/Pic` 时应隐藏并保护 `wallpaper.gray32`，防止误删或作为普通图片展示。
- **硬件安全与零额外待机功耗**：核心仅在非 `PENDING_BOOT` 启动确认期且硬件探测通过时，通过子进程调用 `C1ancher epd static --clear native` 渲染 `wallpaper.gray32`；绘制完成后自动下高压并令屏幕进入硬件深睡，待机功耗与黑白壁纸完全一致。解锁返回桌面时核心自动清除帧缓存并强制首帧走内核慢速全刷，消除跨模式残影；任意校验或驱动失败均自动无缝回退到 `wallpaper.raw` 1-bit 锁屏。
