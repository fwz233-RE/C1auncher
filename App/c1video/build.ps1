[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$Version,
    [string]$FontPath = 'D:\AI\MiSans-Normal.ttf',
    [string]$ResponseTablePath,
    [string]$OutputPath
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$appRoot = [IO.Path]::GetFullPath($PSScriptRoot)
$projectRoot = [IO.Path]::GetFullPath((Join-Path $appRoot '..\..'))
if ([string]::IsNullOrWhiteSpace($OutputPath)) {
    $OutputPath = Join-Path $projectRoot 'build\catalog-payload\c1video\c1video'
}
$OutputPath = [IO.Path]::GetFullPath($OutputPath)
$payloadRoot = Split-Path -Parent $OutputPath
$fontSource = [IO.Path]::GetFullPath($FontPath)
if ($Version -cnotmatch '^(0|[1-9][0-9]*)(\.(0|[1-9][0-9]*)){1,3}$') { throw 'Version must use 2-4 numeric components.' }
if (-not (Test-Path -LiteralPath $fontSource -PathType Leaf)) { throw "Required font is missing: $fontSource" }
[IO.Directory]::CreateDirectory($payloadRoot) | Out-Null
[IO.Directory]::CreateDirectory((Join-Path $payloadRoot 'assets')) | Out-Null

$goCmd = Get-Command 'go' -ErrorAction SilentlyContinue
$goExe = if ($null -ne $goCmd) { $goCmd.Source } else { Join-Path $projectRoot '.toolcache\go1.26.4\go\bin\go.exe' }

Push-Location $appRoot
$oldGOOS = $env:GOOS; $oldGOARCH = $env:GOARCH; $oldGOMIPS = $env:GOMIPS; $oldCGO = $env:CGO_ENABLED
try {
    $env:GOOS = 'windows'; $env:GOARCH = 'amd64'; Remove-Item Env:GOMIPS -ErrorAction SilentlyContinue; $env:CGO_ENABLED = '0'
    & $goExe test -tags headless ./...
    if ($LASTEXITCODE -ne 0) { throw 'Host tests failed.' }

    $env:GOOS = 'linux'; $env:GOARCH = 'mipsle'; $env:GOMIPS = 'hardfloat'; $env:CGO_ENABLED = '0'
    & $goExe build -trimpath -ldflags "-s -w -X main.version=$Version" -o $OutputPath .
    if ($LASTEXITCODE -ne 0) { throw 'MIPS Go build failed.' }
} finally {
    $env:GOOS = $oldGOOS; $env:GOARCH = $oldGOARCH; $env:GOMIPS = $oldGOMIPS; $env:CGO_ENABLED = $oldCGO
    Pop-Location
}

Copy-Item -LiteralPath $fontSource -Destination (Join-Path $payloadRoot 'assets\MiSans-Normal.ttf') -Force
if (-not [string]::IsNullOrWhiteSpace($ResponseTablePath)) {
    Copy-Item -LiteralPath ([IO.Path]::GetFullPath($ResponseTablePath)) -Destination (Join-Path $payloadRoot 'assets\pixel_response.bin') -Force
}
Write-Host "Built $OutputPath"
