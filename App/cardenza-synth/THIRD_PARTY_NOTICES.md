# CardenzaSynth for C1-Slim 第三方与组件许可说明

- `App/cardenza-synth/` 下的 C1-Slim 适配层、四步交互式八音盒引导、墨水屏渲染桥接、ALSA 音频桥接、采样生成器与测试代码为自研源码，遵循本仓库根目录 [LICENSE](../../LICENSE) 所声明的 GNU GPL v3（完整正文位于 [C1ancher/LICENSE](../../C1ancher/LICENSE)）。
- 界面中文字体复用 `C1ancher/src/pkg/text.c` 内置的 GNU Unifont 16.0.04 子集（30,064 字），按 SIL Open Font License 1.1 分发；完整许可位于 [C1ancher/third_party/pkg_font/LICENSE.txt](../../C1ancher/third_party/pkg_font/LICENSE.txt)。
- 中文拼音输入法客户端复用 `term-ime/integration/c1_ime_client.c`，保留 `term-ime` 原项目 MIT 许可声明，见 [term-ime/THIRD_PARTY_NOTICES.md](../../term-ime/THIRD_PARTY_NOTICES.md)。
- 内置八音盒演示音色与首次启动生成的 4 套 Sampler 乐器采样（`MUSICBOX` / `KALIMBA` / `ELECTRIC-EP` / `WARM-BASS`）均由程序纯数学合成，不包含第三方录音或商业采样素材。

## 构建时引用的上游合成器核心（不随本仓库直接收录）

本应用在编译阶段链接外部检出的上游 [203-Systems/CardenzaSynth](https://github.com/203-Systems/CardenzaSynth)（测试基线提交：`9fdc9b32221a49aa259d4857ece1909b0a18f062`）及其子模块，相关上游源码不随本 Git 仓库提交，各自保持原项目版权与许可声明：

- **[203-Systems/CardenzaSynth](https://github.com/203-Systems/CardenzaSynth)**（提交 `9fdc9b32221a49aa259d4857ece1909b0a18f062`）与 **[203-Systems/CardenzaHAL](https://github.com/203-Systems/CardenzaHAL)**（提交 `8a6bfa6c27f6c2cbe9a4e92a3fe96b133ea7c60f`）：上游根目录未附带单独开源许可证文件，不因此声明为 GPL；构建与再分发二进制时请遵循上游项目及 203 Systems 的授权条款。
- **[AMY](https://github.com/shorepine/amy)**（[203-Systems/amy](https://github.com/203-Systems/amy) 分支，提交 `0427e3b58172415edf6b0f504220ab6c79987baa`）：Brian Whitman 与 Daniel PW Ellis，MIT License。
- **[Plaits / eurorack](https://github.com/pichenettes/eurorack)**：Emilie Gillet，MIT License。
