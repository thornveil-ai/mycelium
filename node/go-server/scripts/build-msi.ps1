# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

<#
.SYNOPSIS
    Builds the RigRun MSI installer from the WiX manifest.

.DESCRIPTION
    Compiles the WiX source (.wxs) into an MSI installer package.
    Optionally signs the resulting MSI with signtool.

.PARAMETER Version
    Version string for the installer (e.g., "1.2.3"). Required.

.PARAMETER BinaryPath
    Directory containing rigrun.exe. Defaults to .\dist\windows-amd64\

.PARAMETER ConfigPath
    Directory containing config.example.toml. Defaults to project root.

.PARAMETER OutputPath
    Output directory for the MSI. Defaults to .\dist\

.PARAMETER CertThumbprint
    Optional. If provided, signs the MSI after building.

.EXAMPLE
    .\build-msi.ps1 -Version "1.0.0"

.EXAMPLE
    .\build-msi.ps1 -Version "1.0.0" -CertThumbprint "A1B2C3..."
#>

[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)]
    [ValidatePattern('^\d+\.\d+\.\d+$')]
    [string]$Version,

    [string]$BinaryPath = ".\dist\windows-amd64",
    [string]$ConfigPath = ".",
    [string]$OutputPath = ".\dist",
    [string]$CertThumbprint = ""
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

$ProjectRoot = Split-Path -Parent (Split-Path -Parent $MyInvocation.MyCommand.Path)
$WxsPath = Join-Path $ProjectRoot "build\windows\rigrun.wxs"

Write-Host "=== RigRun MSI Builder ===" -ForegroundColor Cyan
Write-Host "Version:    $Version"
Write-Host "Binary:     $BinaryPath"
Write-Host "WXS:        $WxsPath"
Write-Host "Output:     $OutputPath"
Write-Host ""

# Ensure output directory exists
if (-not (Test-Path $OutputPath)) {
    New-Item -ItemType Directory -Path $OutputPath -Force | Out-Null
}

# Resolve paths
$BinaryPath = Resolve-Path $BinaryPath
$ConfigPath = Resolve-Path $ConfigPath
$OutputPath = Resolve-Path $OutputPath

$WixObjPath = Join-Path $OutputPath "rigrun.wixobj"
$MsiPath = Join-Path $OutputPath "rigrun-$Version.msi"

# Step 1: Compile WiX source (candle)
Write-Host ">>> Running WiX candle (compile)..." -ForegroundColor Yellow
$candleArgs = @(
    $WxsPath,
    "-dVersion=$Version",
    "-dBinaryPath=$BinaryPath",
    "-dConfigPath=$ConfigPath",
    "-out", $WixObjPath,
    "-arch", "x64"
)

& candle.exe @candleArgs
if ($LASTEXITCODE -ne 0) {
    throw "WiX candle failed with exit code $LASTEXITCODE"
}
Write-Host "    Compiled: $WixObjPath" -ForegroundColor Green

# Step 2: Link WiX object (light)
Write-Host ">>> Running WiX light (link)..." -ForegroundColor Yellow
$lightArgs = @(
    "-ext", "WixUIExtension",
    $WixObjPath,
    "-o", $MsiPath,
    "-spdb"   # Suppress PDB generation
)

& light.exe @lightArgs
if ($LASTEXITCODE -ne 0) {
    throw "WiX light failed with exit code $LASTEXITCODE"
}
Write-Host "    Linked: $MsiPath" -ForegroundColor Green

# Step 3: Sign MSI (optional)
if ($CertThumbprint) {
    Write-Host ">>> Signing MSI..." -ForegroundColor Yellow
    $signScript = Join-Path $ProjectRoot "scripts\sign-windows.ps1"
    & $signScript -BinaryPath $MsiPath -CertThumbprint $CertThumbprint
}

# Summary
$msiSize = (Get-Item $MsiPath).Length / 1MB
Write-Host ""
Write-Host "=== MSI Build Complete ===" -ForegroundColor Cyan
Write-Host "Output: $MsiPath"
Write-Host "Size:   $([math]::Round($msiSize, 2)) MB"
Write-Host ""
Write-Host "Install:  msiexec /i `"$MsiPath`""
Write-Host "Silent:   msiexec /i `"$MsiPath`" /quiet /norestart"
