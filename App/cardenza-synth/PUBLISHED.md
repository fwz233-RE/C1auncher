# CardenzaSynth 0.3.0 发布记录

2026-12-02 已使用作者 `fwz233` 发布令牌上传至 C1-Slim 正式应用仓库，并从公网重新下载服务端归档完成哈希与内容回验。

- ID：`cardenza-synth`；显示名：`CardenzaSynth`；作者：`fwz233`
- 版本：`0.3.0`；入口：`cardenza-synth`；启动模式：`direct`
- 发布及回验时目录序列：`222`
- 服务端归档：`objects/5aab204c87fe1b057b4ae992deaa415f455e675d1fbcc125f46facf2a5e1e819.tar.gz`
- 服务端包大小：`2,838,508` 字节
- 服务端包 SHA256：`5aab204c87fe1b057b4ae992deaa415f455e675d1fbcc125f46facf2a5e1e819`
- 本地/服务端 ELF（`payload/cardenza-synth`，`5,606,624` 字节）SHA256：`a0c57649811f983b1cbc39da78893dc062039e5dab0af768a64f94ce23bd3c3a`

## 校验与包含内容

- 目标 ELF 为 Linux ELF32 MIPS32r2 小端 o32 硬浮点静态链接程序，零 `INTERP` / `NEEDED` 动态依赖。
- 主机测试 `test_c1_cardenza` 全部通过；真机 `MagicPen-967fa9` 已完成实屏刷新（无白屏与残影）、小喇叭音频播放（无破音）、4 轨实时合成（3.69x 实时速度）、`/run/c1-ime/socket` 中文拼音输入法、中文标签持久化、48 kHz 麦克风实采与自动采样包生成验证。
- 包内共 6 个 payload 文件：`payload/cardenza-synth`、`payload/THIRD_PARTY_NOTICES.md`、`payload/licenses/GPL-3.0-LICENSE.txt`、`payload/licenses/Unifont-LICENSE.txt`、`payload/licenses/AMY-LICENSE.txt`、`payload/licenses/Plaits-eurorack-LICENSE.txt`；未包含任何发布令牌、用户数据或本地构建缓存。
- 设备端用户可在 APP 列表刷新后下载安装 `CardenzaSynth` `0.3.0`；后续版本更新保持相同 `cardenza-synth` ID 与 `fwz233` 令牌并递增版本号。
