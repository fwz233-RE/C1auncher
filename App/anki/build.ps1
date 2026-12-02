[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$Version,
    [string]$OutputPath
)
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$appRoot = [IO.Path]::GetFullPath($PSScriptRoot)
$projectRoot = [IO.Path]::GetFullPath((Join-Path $appRoot '..\..'))
if ([string]::IsNullOrWhiteSpace($OutputPath)) {
    $OutputPath = Join-Path $projectRoot "build\anki-$Version\payload\anki"
}
$OutputPath = [IO.Path]::GetFullPath($OutputPath)
$payloadRoot = Split-Path -Parent $OutputPath
if ($Version -cnotmatch '^(0|[1-9][0-9]*)(\.(0|[1-9][0-9]*)){1,3}$') { throw 'Version must use 2-4 numeric components.' }
[IO.Directory]::CreateDirectory($payloadRoot) | Out-Null

$goCmd = Get-Command 'go' -ErrorAction SilentlyContinue
$go = if ($null -ne $goCmd) { $goCmd.Source } else { Join-Path $projectRoot '.toolcache\go1.26.4\go\bin\go.exe' }
if (-not (Test-Path -LiteralPath $go -PathType Leaf)) { throw "Go toolchain not found: $go" }

Push-Location $appRoot
$oldGOOS = $env:GOOS
$oldGOARCH = $env:GOARCH
$oldGOMIPS = $env:GOMIPS
$oldCGO = $env:CGO_ENABLED
try {
    $env:GOOS = 'windows'; $env:GOARCH = 'amd64'; $env:CGO_ENABLED = '0'
    Remove-Item Env:GOMIPS -ErrorAction SilentlyContinue
    & $go test -tags headless ./...
    if ($LASTEXITCODE -ne 0) { throw 'Host tests failed.' }
    & $go vet -tags headless ./...
    if ($LASTEXITCODE -ne 0) { throw 'Host vet failed.' }

    $env:GOOS = 'linux'; $env:GOARCH = 'mipsle'; $env:GOMIPS = 'hardfloat'; $env:CGO_ENABLED = '0'
    & $go vet ./...
    if ($LASTEXITCODE -ne 0) { throw 'MIPS Go vet failed.' }
    & $go build -trimpath -ldflags "-s -w -X main.version=$Version" -o $OutputPath .
    if ($LASTEXITCODE -ne 0) { throw 'MIPS Go build failed.' }

    Copy-Item -LiteralPath (Join-Path $appRoot 'assets\font-LICENSE.txt') -Destination (Join-Path $payloadRoot 'font-LICENSE.txt') -Force
    Copy-Item -LiteralPath (Join-Path $projectRoot 'C1ancher\LICENSE') -Destination (Join-Path $payloadRoot 'LICENSE') -Force
    foreach ($name in @('README.md', 'CHANGELOG.md', 'THIRD_PARTY_NOTICES.md')) {
        Copy-Item -LiteralPath (Join-Path $appRoot $name) -Destination (Join-Path $payloadRoot $name) -Force
    }
} finally {
    $env:GOOS = $oldGOOS; $env:GOARCH = $oldGOARCH; $env:GOMIPS = $oldGOMIPS; $env:CGO_ENABLED = $oldCGO
    Pop-Location
}

$wslPath = '/mnt/' + $OutputPath.Substring(0, 1).ToLowerInvariant() + '/' + $OutputPath.Substring(3).Replace('\', '/')
wsl.exe -d Ubuntu-22.04 -- sh -lc "set -eu; file '$wslPath' | grep -q 'ELF 32-bit LSB executable, MIPS'; file '$wslPath' | grep -q 'statically linked'; readelf -A '$wslPath' | grep -q 'Hard float (double precision)'; ! readelf -l '$wslPath' | grep -q INTERP"
if ($LASTEXITCODE -ne 0) { throw 'The anki binary failed MIPS ABI validation.' }
Write-Output $OutputPath
