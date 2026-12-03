[CmdletBinding()]
param([string]$Version = '0.1.0', [string]$OutputPath)
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
if ($Version -cnotmatch '^(0|[1-9][0-9]*)(\.(0|[1-9][0-9]*)){1,3}$') { throw 'Invalid numeric version.' }
$repoRoot = Split-Path -Parent $PSScriptRoot
if ([string]::IsNullOrWhiteSpace($OutputPath)) {
 $OutputPath = Join-Path $repoRoot 'build\catalog-payload\newpiano\newpiano'
}
$OutputPath = [IO.Path]::GetFullPath($OutputPath)
[void][IO.Directory]::CreateDirectory((Split-Path -Parent $OutputPath))
$goBin = Join-Path $repoRoot '.toolcache\go1.26.4\go\bin\go.exe'
if (-not (Test-Path -LiteralPath $goBin -PathType Leaf)) { $goBin = 'go' }
Push-Location $PSScriptRoot
$old = @{}; foreach ($name in @('GOOS','GOARCH','GOMIPS','CGO_ENABLED')) { $old[$name] = [Environment]::GetEnvironmentVariable($name, 'Process') }
try {
 $env:GOOS='windows'; $env:GOARCH='amd64'; $env:CGO_ENABLED='0'; Remove-Item Env:GOMIPS -ErrorAction SilentlyContinue
 & $goBin test ./...
 if ($LASTEXITCODE -ne 0) { throw 'Host tests failed.' }
 & $goBin vet ./...
 if ($LASTEXITCODE -ne 0) { throw 'Go vet failed.' }
 $env:GOOS='linux'; $env:GOARCH='mipsle'; $env:GOMIPS='hardfloat'
 & $goBin build -trimpath -ldflags "-s -w -X main.version=$Version" -o $OutputPath .
 if ($LASTEXITCODE -ne 0) { throw 'MIPS build failed.' }
} finally {
 foreach ($name in $old.Keys) { [Environment]::SetEnvironmentVariable($name,$old[$name],'Process') }; Pop-Location
}
# Native Go verifier keeps ABI validation available when WSL is unavailable.
Push-Location $PSScriptRoot
try {
 & $goBin run ./tests/check-elf $OutputPath
 if ($LASTEXITCODE -ne 0) { throw 'MIPS ABI verification failed.' }
} finally { Pop-Location }
Write-Output "Built newpiano $Version : $OutputPath"
