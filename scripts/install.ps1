# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
# SPDX-License-Identifier: LicenseRef-Proprietary
#
# install.ps1: install mycelium-node on Windows (PowerShell 5.1+ or PowerShell 7+).
#
# Usage (run from a PowerShell prompt with the repo checked out):
#   .\install.ps1                              # build from source, install, init
#   .\install.ps1 -NoInit                      # skip running init
#   .\install.ps1 -Prefix 'C:\Tools\Mycelium'  # custom install dir
#   .\install.ps1 -Service                     # register a Scheduled Task
#
# Behavior:
#   1. If a pre-built binary is at $env:MYCELIUM_BIN, copy it.
#   2. Otherwise, build from source if Go is on PATH (default $env:MYCELIUM_SRC
#      points at <repo>\node\go-server).
#   3. Place the binary at -Prefix (default %LOCALAPPDATA%\Mycelium).
#   4. Add the install dir to the user PATH if missing.
#   5. Optionally register a Scheduled Task that runs 'mycelium-node start'
#      at logon.
#   6. Run 'mycelium-node init' to write the default node-config.yaml.

[CmdletBinding()]
param(
    [string]$Prefix,
    [switch]$NoInit,
    [switch]$Service
)

$ErrorActionPreference = 'Stop'
$ProgName = 'mycelium-node'

# Default install location: per-user, no admin needed.
if (-not $Prefix) {
    $Prefix = Join-Path $env:LOCALAPPDATA 'Mycelium'
}

# Locate source repo: script lives in <repo>\scripts, source under <repo>\node\go-server.
$ScriptDir = Split-Path -Parent $MyInvocation.MyCommand.Definition
$RepoRoot  = Split-Path -Parent $ScriptDir
$GoSrc     = if ($env:MYCELIUM_SRC) { $env:MYCELIUM_SRC } else { Join-Path $RepoRoot 'node\go-server' }
$Prebuilt  = if ($env:MYCELIUM_BIN) { $env:MYCELIUM_BIN } else { Join-Path $env:TEMP "$ProgName-windows-amd64.exe" }

$Target = Join-Path $Prefix "$ProgName.exe"

if (-not (Test-Path $Prefix)) {
    New-Item -ItemType Directory -Path $Prefix -Force | Out-Null
}

function Build-FromSource {
    if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
        throw "no pre-built binary at '$Prebuilt' and 'go' is not on PATH; install Go 1.24+ or set MYCELIUM_BIN"
    }
    if (-not (Test-Path $GoSrc)) {
        throw "Go source tree not found at '$GoSrc'; set MYCELIUM_SRC"
    }
    Write-Host "install: building from source ($GoSrc) ..."
    Push-Location $GoSrc
    try {
        $stamp = (Get-Date -Format 'yyyyMMdd-HHmmss')
        & go build -ldflags "-s -w -X main.version=$stamp" -o $Target .\cmd\mesh-node
        if ($LASTEXITCODE -ne 0) {
            throw "go build failed with exit code $LASTEXITCODE"
        }
    } finally {
        Pop-Location
    }
}

if (Test-Path $Prebuilt) {
    Write-Host "install: copying pre-built binary $Prebuilt -> $Target"
    Copy-Item -Path $Prebuilt -Destination $Target -Force
} else {
    Build-FromSource
}

Write-Host "install: $ProgName installed to $Target"

# Verify the binary runs.
$versionOutput = & $Target version 2>&1
if ($LASTEXITCODE -ne 0) {
    Write-Warning "version probe failed; the binary may be broken: $versionOutput"
} else {
    Write-Host "install: $versionOutput"
}

# Add install dir to user PATH if missing.
$userPath = [Environment]::GetEnvironmentVariable('PATH', 'User')
if (-not $userPath) { $userPath = '' }
$pathParts = $userPath -split ';' | Where-Object { $_ -ne '' }
if ($pathParts -notcontains $Prefix) {
    $newPath = (@($Prefix) + $pathParts) -join ';'
    [Environment]::SetEnvironmentVariable('PATH', $newPath, 'User')
    Write-Host "install: added $Prefix to user PATH (open a new terminal to pick it up)"
}

if (-not $NoInit) {
    Write-Host ""
    Write-Host "Running 'mycelium-node init' ..."
    & $Target init --force
    if ($LASTEXITCODE -ne 0) {
        throw "init failed (exit $LASTEXITCODE); re-run manually: $Target init --force"
    }
}

if ($Service) {
    Write-Host ""
    Write-Host "install: registering Scheduled Task 'MyceliumNode' ..."
    $action = New-ScheduledTaskAction -Execute $Target -Argument 'start'
    $trigger = New-ScheduledTaskTrigger -AtLogOn -User $env:USERNAME
    $settings = New-ScheduledTaskSettingsSet `
        -AllowStartIfOnBatteries `
        -DontStopIfGoingOnBatteries `
        -StartWhenAvailable `
        -RestartOnIdle:$false
    $principal = New-ScheduledTaskPrincipal -UserId $env:USERNAME -LogonType Interactive
    Register-ScheduledTask -TaskName 'MyceliumNode' `
        -Action $action -Trigger $trigger -Settings $settings -Principal $principal `
        -Description 'Mycelium mesh node (auto-started at logon)' -Force | Out-Null
    Write-Host "install: Scheduled Task registered. It will start at next logon."
    Write-Host "install: run now: Start-ScheduledTask -TaskName 'MyceliumNode'"
}

Write-Host ""
Write-Host "Done. Next steps:"
Write-Host "  $ProgName status    # show config + recommendation"
Write-Host "  $ProgName start     # run the node in the foreground"
