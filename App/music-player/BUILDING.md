# 从对应源码重建 Music Player 0.3.8

完整对应源码公开于 https://github.com/fwz233-RE/C1auncher （`App/music-player` 与 `App/c1device`），包含构建/打包脚本、锁定依赖 `go.mod`/`go.sum` 以及完整 GPL/BSD/MiSans 协议说明。原样 MiSans Normal 4.003 仅随使用它的应用 payload 分发；TTF 不是 ELF 编译输入，源码仓库不收录字体，避免单独字体分发。原字体 SHA256 为 `1a5f4112daaa9473747c6834041646cc9b2c338cb40ab5dbb2f0161f8968ca10`。

使用官方 Go 1.26.4（https://go.dev/dl/，源码 https://go.dev/dl/go1.26.4.src.tar.gz）。克隆仓库后，在 Windows PowerShell 中令 `$repo` 指向仓库绝对路径：

    $env:GOTOOLCHAIN = 'local'
    $env:GOWORK = 'off'
    $env:GOFLAGS = ''
    $env:GOOS = 'windows'; $env:GOARCH = 'amd64'; $env:CGO_ENABLED = '0'
    cd "$repo/App/c1device"
    go test -count=1 ./...
    go vet ./...
    cd "$repo/App/music-player"
    go test -tags headless -count=1 ./...
    go vet -tags headless ./...
    $env:GOOS = 'linux'; $env:GOARCH = 'mipsle'; $env:GOMIPS = 'hardfloat'
    go build -trimpath -ldflags '-s -w -X main.version=0.3.8' -o music-player .

完整测试默认使用测试依赖内的 Go 字体，不需要下载 MiSans；可设 `C1_FONT_PATH` 为同一应用 payload 中的原字体再验证该字体。`go.sum` 会校验固定版本依赖（`golang.org/x/image v0.45.0`、`golang.org/x/sys v0.47.0`、`golang.org/x/text v0.41.0`）。Go 编译器/标准运行时作为一般工具链不重复收录，固定版本官方来源见上。

重建完整设备目录时使用 `build.ps1 -Version 0.3.8 -FontPath <同一应用payload/assets/MiSans-Normal.ttf> -OutputPath <新目录/music-player>`；须保留其配套完整许可。需要 WSL file/readelf 做脚本 ABI 检查。不要替换、修改或单独再分发 MiSans；完整协议和官方来源见 `licenses/MiSans-LICENSE.pdf`（官方四页原件）、`licenses/MiSans-LICENSE.txt`（完整提取文本）、`licenses/MiSans-SOURCE.md`。

打包：`py tools/prepare_release.py --version 0.3.8 --binary <已验证ELF> --font <原字体> --stage <不存在的新目录>`（默认不内嵌离线源码压缩包以减小设备包体积；如需离线源码包可显式附加 `--bundle-source`）。工具没有字体的本机路径默认值，校验固定原始字体哈希与全部 Go 模块许可，直接从允许清单生成新目录，绝不复制或覆盖旧 stage，不包含用户媒体、服务器/发布器/安装器/InkWars 或任何秘密。仅本地准备，不签名、不上传。
