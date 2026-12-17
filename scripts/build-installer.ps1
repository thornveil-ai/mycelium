# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
# SPDX-License-Identifier: LicenseRef-Proprietary
#
# build-installer.ps1: produce Mycelium-Setup.exe by:
#   1. Building mycelium-node.exe + mycelium-tray.exe
#   2. Staging them into cmd/mycelium-setup/embedded/
#   3. Building cmd/mycelium-setup -> Mycelium-Setup.exe
#
# Usage:
#   .\scripts\build-installer.ps1                # release build
#   .\scripts\build-installer.ps1 -Out D:\dist   # custom output dir
#   .\scripts\build-installer.ps1 -Version v0.1.0

[CmdletBinding()]
param(
    [string]$Out = (Join-Path $env:TEMP 'mycelium-installer'),
    [string]$Version = 'v0.1.0-phaseA'
)

$ErrorActionPreference = 'Stop'

$ScriptDir = Split-Path -Parent $MyInvocation.MyCommand.Definition
$RepoRoot  = Split-Path -Parent $ScriptDir
$GoSrc     = Join-Path $RepoRoot 'node\go-server'
$Embedded  = Join-Path $GoSrc 'cmd\mycelium-setup\embedded'

if (-not (Test-Path $Out))      { New-Item -ItemType Directory -Path $Out      -Force | Out-Null }
if (-not (Test-Path $Embedded)) { New-Item -ItemType Directory -Path $Embedded -Force | Out-Null }

function Build([string]$pkg, [string]$outName, [string]$ldflagsExtra = '') {
    $outPath = Join-Path $Out $outName
    $ldflags = "-s -w -X main.version=$Version"
    if ($ldflagsExtra) { $ldflags = "$ldflags $ldflagsExtra" }
    Write-Host ('build: {0} -> {1}' -f $pkg, $outPath)
    Push-Location $GoSrc
    try {
        & go build -ldflags $ldflags -o $outPath $pkg
        if ($LASTEXITCODE -ne 0) { throw "go build $pkg failed (exit $LASTEXITCODE)" }
    } finally {
        Pop-Location
    }
}

function CrossBuild([string]$pkg, [string]$outName, [string]$goos, [string]$goarch, [string]$ldflagsExtra = '') {
    $outPath = Join-Path $Out $outName
    $ldflags = "-s -w -X main.version=$Version"
    if ($ldflagsExtra) { $ldflags = "$ldflags $ldflagsExtra" }
    Write-Host ('cross-build: {0,-22} {1}/{2,-5} -> {3}' -f $pkg, $goos, $goarch, $outPath)
    Push-Location $GoSrc
    try {
        $env:GOOS = $goos; $env:GOARCH = $goarch
        & go build -ldflags $ldflags -o $outPath $pkg
        if ($LASTEXITCODE -ne 0) { throw "cross-build $pkg ($goos/$goarch) failed" }
    } finally {
        Remove-Item Env:GOOS -ErrorAction SilentlyContinue
        Remove-Item Env:GOARCH -ErrorAction SilentlyContinue
        Pop-Location
    }
}

# 1. Host-platform binaries (the install-prefix copies).
Build './cmd/mesh-node'      'mycelium-node.exe'
Build './cmd/mycelium-tray'  'mycelium-tray.exe'  '-H=windowsgui'

# 2. Cross-compile daemon for every supported platform so the welcome
#    page can serve all of them. Tray cross-platform deferred.
CrossBuild './cmd/mesh-node' 'mycelium-node-windows-amd64.exe' 'windows' 'amd64'
CrossBuild './cmd/mesh-node' 'mycelium-node-linux-amd64'       'linux'   'amd64'
CrossBuild './cmd/mesh-node' 'mycelium-node-linux-arm64'       'linux'   'arm64'
CrossBuild './cmd/mesh-node' 'mycelium-node-darwin-amd64'      'darwin'  'amd64'
CrossBuild './cmd/mesh-node' 'mycelium-node-darwin-arm64'      'darwin'  'arm64'

# 3. Stage everything into embedded/.
Copy-Item -Force -Path (Join-Path $Out 'mycelium-node.exe')               -Destination (Join-Path $Embedded 'mycelium-node.exe')
Copy-Item -Force -Path (Join-Path $Out 'mycelium-tray.exe')               -Destination (Join-Path $Embedded 'mycelium-tray.exe')
Copy-Item -Force -Path (Join-Path $Out 'mycelium-node-windows-amd64.exe') -Destination (Join-Path $Embedded 'mycelium-node-windows-amd64.exe')
Copy-Item -Force -Path (Join-Path $Out 'mycelium-node-linux-amd64')       -Destination (Join-Path $Embedded 'mycelium-node-linux-amd64')
Copy-Item -Force -Path (Join-Path $Out 'mycelium-node-linux-arm64')       -Destination (Join-Path $Embedded 'mycelium-node-linux-arm64')
Copy-Item -Force -Path (Join-Path $Out 'mycelium-node-darwin-amd64')      -Destination (Join-Path $Embedded 'mycelium-node-darwin-amd64')
Copy-Item -Force -Path (Join-Path $Out 'mycelium-node-darwin-arm64')      -Destination (Join-Path $Embedded 'mycelium-node-darwin-arm64')

# 4. Setup binary: GUI mode (MessageBox for prompts), embeds the lot.
Build './cmd/mycelium-setup' 'Mycelium-Setup.exe'  '-H=windowsgui'

# 5. Clean staged binaries (avoid accidental re-embed by a non-staged build).
Get-ChildItem $Embedded -File | Where-Object { $_.Name -ne 'README.txt' } | Remove-Item -ErrorAction SilentlyContinue

$installer = Get-Item (Join-Path $Out 'Mycelium-Setup.exe')
Write-Host ''
Write-Host 'Installer ready:'
Write-Host ('  {0}  ({1:N1} MB)' -f $installer.FullName, ($installer.Length/1MB))
Write-Host ''
Write-Host 'Double-click to install. Pass --silent to bypass the Yes/No prompt.'
