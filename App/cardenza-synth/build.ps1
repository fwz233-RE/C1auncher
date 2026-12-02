param(
    [string]$Version = "0.3.0",
    [switch]$SkipHostTest,
    [switch]$Package,
    [switch]$Push,
    [string]$Device = "",
    [string]$RemotePath = "/storage/c1/cardenza/cardenza-synth"
)

$ErrorActionPreference = "Stop"

$scriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$repoRoot = Split-Path -Parent (Split-Path -Parent $scriptDir)
$wslDir = (wsl -e wslpath -a $scriptDir).Trim()
$wslRoot = (wsl -e wslpath -a $repoRoot).Trim()

if (-not $SkipHostTest) {
    Write-Host "[1/2] Building and running host tests in WSL (version $Version)..."
    wsl -e bash -lc "cd '$wslDir' && cmake -S . -B build-host -DCMAKE_BUILD_TYPE=Release -DC1_BUILD_TESTS=ON -DC1_APP_VERSION='$Version' && cmake --build build-host -j4 && ctest --test-dir build-host --output-on-failure"
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
}

Write-Host "[2/2] Cross-compiling static MIPS32r2 binary and verifying ELF..."
wsl -e bash -lc "cd '$wslDir' && cmake -S . -B build-mips -DCMAKE_TOOLCHAIN_FILE='$wslRoot/term-ime/integration/mips/toolchain.cmake' -DCMAKE_BUILD_TYPE=Release -DC1_BUILD_TESTS=OFF -DC1_STATIC_MIPS=ON -DC1_APP_VERSION='$Version' && make verify"
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

$binPath = Join-Path $scriptDir "build-mips\cardenza-synth.stripped"
$binSize = (Get-Item $binPath).Length
Write-Host "Built: $binPath ($binSize bytes)"

if ($Package) {
    $releaseDir = Join-Path $scriptDir "build-mips\release\cardenza-synth-$Version"
    $payloadDir = Join-Path $releaseDir "payload"
    $licensesDir = Join-Path $payloadDir "licenses"
    New-Item -ItemType Directory -Force -Path $licensesDir | Out-Null

    $outBin = Join-Path $payloadDir "cardenza-synth"
    Copy-Item -Force $binPath $outBin
    $sha = (Get-FileHash -Algorithm SHA256 $outBin).Hash.ToLower()
    Set-Content -NoNewline -Path (Join-Path $releaseDir "cardenza-synth.sha256") -Value "$sha  cardenza-synth`n"

    $notices = Join-Path $scriptDir "THIRD_PARTY_NOTICES.md"
    if (Test-Path $notices) {
        Copy-Item -Force $notices (Join-Path $payloadDir "THIRD_PARTY_NOTICES.md")
    }

    $gplLicense = Join-Path $repoRoot "C1ancher\LICENSE"
    if (Test-Path $gplLicense) {
        Copy-Item -Force $gplLicense (Join-Path $licensesDir "GPL-3.0-LICENSE.txt")
    }

    $fontLicense = Join-Path $repoRoot "C1ancher\third_party\pkg_font\LICENSE.txt"
    if (Test-Path $fontLicense) {
        Copy-Item -Force $fontLicense (Join-Path $licensesDir "Unifont-LICENSE.txt")
    }

    $cardenzaRoots = @(
        (Join-Path $scriptDir "third_party\CardenzaSynth"),
        (Join-Path $repoRoot ".scratch\CardenzaSynth")
    )
    foreach ($cr in $cardenzaRoots) {
        $amyLic = Join-Path $cr "Library\third_party\amy\LICENSE"
        if (Test-Path $amyLic) {
            Copy-Item -Force $amyLic (Join-Path $licensesDir "AMY-LICENSE.txt")
            $eurorackLic = Join-Path $cr "Library\third_party\eurorack\LICENSE"
            if (Test-Path $eurorackLic) {
                Copy-Item -Force $eurorackLic (Join-Path $licensesDir "Plaits-eurorack-LICENSE.txt")
            }
            break
        }
    }

    $notes = @"
# CardenzaSynth for C1-Slim ($Version)

- Target: Linux ELF32 MIPS32r2 little-endian o32 hard-float (static, zero dynamic dependencies)
- Binary: payload/cardenza-synth ($binSize bytes, <= 16 MiB single-binary limit)
- SHA256: $sha
- Built-in Font: GNU Unifont 16.0.04 subset (30,064 glyphs, SIL OFL 1.1; see payload/licenses/Unifont-LICENSE.txt)
- Third-Party & Upstream Notices: see payload/THIRD_PARTY_NOTICES.md
"@
    Set-Content -Path (Join-Path $releaseDir "RELEASE-NOTES.md") -Value $notes -Encoding UTF8
    Write-Host "Packaged release directory: $releaseDir"
    Write-Host "  SHA256: $sha"
}

if ($Push) {
    $adb = if (Test-Path "D:\platform-tools\adb.exe") { "D:\platform-tools\adb.exe" } else { "adb" }
    $adbArgs = @()
    if ($Device -ne "") { $adbArgs += @("-s", $Device) }
    $remoteDir = ($RemotePath -replace "/[^/]+$", "")
    Write-Host "Pushing binary to $RemotePath..."
    & $adb @adbArgs shell "mkdir -p '$remoteDir'"
    & $adb @adbArgs push $binPath $RemotePath
    & $adb @adbArgs shell "chmod 755 '$RemotePath'"
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
    Write-Host "Pushed successfully. Launch with: $RemotePath"
}
