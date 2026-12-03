[CmdletBinding()]
param(
    [string]$Version = '0.1.2',
    [string]$OutputPath
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
if ($Version -cnotmatch '^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$') {
    throw 'Version must be a three-component numeric version.'
}
$appRoot = [IO.Path]::GetFullPath($PSScriptRoot)
$projectRoot = [IO.Path]::GetFullPath((Join-Path $appRoot '..\..'))
if ([string]::IsNullOrWhiteSpace($OutputPath)) {
    $OutputPath = Join-Path $projectRoot 'build\catalog-payload\pelican\pelican'
}
$OutputPath = [IO.Path]::GetFullPath($OutputPath)
[IO.Directory]::CreateDirectory((Split-Path -Parent $OutputPath)) | Out-Null

$goCmd = Get-Command 'go' -ErrorAction SilentlyContinue
$goExe = if ($null -ne $goCmd) { $goCmd.Source } else { Join-Path $projectRoot '.toolcache\go1.26.4\go\bin\go.exe' }
if (-not (Test-Path -LiteralPath $goExe -PathType Leaf)) {
    throw "Go executable not found: $goExe"
}

$oldGOOS = $env:GOOS
$oldGOARCH = $env:GOARCH
$oldGOMIPS = $env:GOMIPS
$oldCGO = $env:CGO_ENABLED
Push-Location $appRoot
try {
    $env:GOOS = 'windows'
    $env:GOARCH = 'amd64'
    $env:CGO_ENABLED = '0'
    Remove-Item Env:GOMIPS -ErrorAction SilentlyContinue
    & $goExe test -tags headless ./...
    if ($LASTEXITCODE -ne 0) { throw 'Host tests failed.' }
    & $goExe vet -tags headless ./...
    if ($LASTEXITCODE -ne 0) { throw 'Host vet failed.' }

    $env:GOOS = 'linux'
    $env:GOARCH = 'mipsle'
    $env:GOMIPS = 'hardfloat'
    $env:CGO_ENABLED = '0'
    & $goExe vet ./...
    if ($LASTEXITCODE -ne 0) { throw 'Device vet failed.' }
    & $goExe build -trimpath -ldflags "-s -w -X main.version=$Version" -o $OutputPath .
    if ($LASTEXITCODE -ne 0) { throw 'Device build failed.' }
} finally {
    $env:GOOS = $oldGOOS
    $env:GOARCH = $oldGOARCH
    $env:GOMIPS = $oldGOMIPS
    $env:CGO_ENABLED = $oldCGO
    Pop-Location
}
Write-Output $OutputPath
