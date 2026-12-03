# 从对应源码重建 Book Reader 0.1.24

完整对应源码公开于 https://github.com/fwz233-RE/C1auncher ，包含 `App/book-reader`、`App/c1device`、位图输入 `assets/pkg-font.bin`、生成脚本及 `C1ancher/src/pkg/font_generated.h`、锁定依赖 `go.mod`/`go.sum` 以及完整 GPL/OFL/BSD 许可。设备端安装包自 `0.1.24` 起默认不再内嵌离线源码压缩包，仅保留主程序、文档与全部许可文本。

使用官方 Go 1.26.4（https://go.dev/dl/，工具链源码 https://go.dev/dl/go1.26.4.src.tar.gz）。克隆仓库后，在 Windows PowerShell 设置以下环境，`$repo` 指向仓库绝对路径：

    $env:GOTOOLCHAIN = 'local'
    $env:GOWORK = 'off'
    $env:GOFLAGS = ''
    $env:GOOS = 'windows'; $env:GOARCH = 'amd64'; $env:CGO_ENABLED = '0'
    cd "$repo/App/c1device"
    go test -count=1 ./...
    go vet ./...
    cd "$repo/App/book-reader"
    go test -tags headless -count=1 ./...
    go vet -tags headless ./...
    $env:GOOS = 'linux'; $env:GOARCH = 'mipsle'; $env:GOMIPS = 'hardfloat'
    go build -trimpath -ldflags '-s -w -X main.version=0.1.24' -o book-reader .

`go.sum` 会验证全部固定版本依赖（`golang.org/x/image v0.45.0`、`golang.org/x/text v0.41.0`、`golang.org/x/sys v0.47.0`）。Go 编译器/标准运行时是一般工具链，不重复收录其源码包，使用上方固定版本官方来源。

也可运行 `build.ps1 -Version 0.1.24 -OutputPath <新输出路径>`（需要 WSL 的 file/readelf 检查 ABI）。验证 ELF 应与同次发布 payload 的 `book-reader` 逐字节一致；测试不使用用户书籍，可选样本测试未配置时明确跳过。复制/发布时保持应用许可证与第三方声明完整。

打包工具 `tools/prepare_release.py --version 0.1.24 --binary <已验证ELF> --stage <不存在的新目录>` 仅冻结允许清单本地材料，不签名、不上传，且不修改旧目录（默认不内嵌离线源码压缩包；如需离线源码包可显式附加 `--bundle-source`）。准备时必须能读取固定版本 Go 依赖缓存，或允许 Go 正常获取公共依赖。
