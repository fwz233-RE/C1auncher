# C1 Anki 0.1.0 发布记录

2026-12-02 已发布正式应用仓库，并从公网重新下载完成哈希与内容回验。

- ID：`anki`；显示名：`Anki`；作者：`fwz233`
- 版本：`0.1.0`；入口：`anki`；模式：`direct`
- 发布后目录序列：225
- 服务端包大小：1,963,089 字节
- 服务端包 SHA256：`9879cf94b2977d256614875a66c2f99af36e185097d94a641045ad32802daaa3`
- 本地 / 服务端 ELF SHA256：`e4d07c7580fb4b6d89c6198036fbab5cbed7d159f6a3eaf4dee0b8402855c78b`

默认词库目录为 `/storage/mtp/Anki`，学习进度与配置目录为 `/storage/c1/anki`。主机端 12 项单元测试、`go vet`、MIPS32 硬浮点静态 ELF ABI 校验，以及 `qemu-mipsel` 下 `--version` 与全部 12 项 MIPS 单元测试均已通过；实体设备真机验收待后续确认。设备用户可在 APP 列表刷新并下载安装 Anki 0.1.0。
