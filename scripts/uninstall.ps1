# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
# SPDX-License-Identifier: LicenseRef-Proprietary
#
# uninstall.ps1: remove mycelium-node from Windows.

[CmdletBinding()]
param(
    [string]$Prefix,
    [switch]$Purge
)

$ErrorActionPreference = 'Stop'
$ProgName = 'mycelium-node'

if (-not $Prefix) {
    $Prefix = Join-Path $env:LOCALAPPDATA 'Mycelium'
}

$Target = Join-Path $Prefix "$ProgName.exe"
if (Test-Path $Target) {
    Remove-Item -Path $Target -Force
    Write-Host "uninstall: removed $Target"
} else {
    Write-Host "uninstall: no binary found at $Target"
}

# Drop the install dir from user PATH if we put it there.
$userPath = [Environment]::GetEnvironmentVariable('PATH', 'User')
if ($userPath) {
    $parts = $userPath -split ';' | Where-Object { $_ -ne '' -and $_ -ne $Prefix }
    [Environment]::SetEnvironmentVariable('PATH', ($parts -join ';'), 'User')
    Write-Host "uninstall: removed $Prefix from user PATH"
}

# Scheduled Task cleanup.
try {
    if (Get-ScheduledTask -TaskName 'MyceliumNode' -ErrorAction SilentlyContinue) {
        Unregister-ScheduledTask -TaskName 'MyceliumNode' -Confirm:$false
        Write-Host "uninstall: removed Scheduled Task 'MyceliumNode'"
    }
} catch {
    Write-Host "uninstall: failed to remove Scheduled Task: $($_.Exception.Message)"
}

if ($Purge) {
    $cfgPath = Join-Path $env:APPDATA 'Mycelium\node-config.yaml'
    if (Test-Path $cfgPath) {
        Remove-Item $cfgPath -Force
        Write-Host "uninstall: removed $cfgPath"
    }
} else {
    Write-Host "uninstall: kept node-config.yaml (use -Purge to delete)"
}

Write-Host "Done."
