# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

# build_fips.ps1 - FIPS build for Windows
# NOTE: Go BoringCrypto is Linux-only. For Windows FIPS,
# Microsoft's Go fork with CNG backend is required.
# See: https://github.com/microsoft/go
#
# This script builds a standard binary with FIPS mode flags for
# configuration purposes. It does NOT produce a FIPS-validated binary
# on standard Go. For true FIPS 140-2 validation on Windows:
#   1. Install Microsoft Go fork (https://github.com/microsoft/go)
#   2. Build with: GOEXPERIMENT=cngcrypto go build ...
#
# Usage: .\scripts\build_fips.ps1 [-Output rigrun-fips.exe]

param(
    [string]$Output = "rigrun-fips.exe"
)

$ErrorActionPreference = "Stop"

Write-Host "WARNING: Native BoringCrypto is not available on Windows." -ForegroundColor Yellow
Write-Host "Building with FIPS flags for configuration purposes only." -ForegroundColor Yellow
Write-Host "For true FIPS validation on Windows, use Microsoft Go fork." -ForegroundColor Yellow
Write-Host ""

$Version = git describe --tags --always --dirty 2>$null
if (-not $Version) { $Version = "dev" }
$BuildTime = (Get-Date).ToUniversalTime().ToString("yyyy-MM-ddTHH:mm:ssZ")

Write-Host "Building RigRun with FIPS configuration flags..."
Write-Host "  Output: $Output"
Write-Host "  Version: $Version"

go build `
    -ldflags "-X main.version=$Version -X main.buildTime=$BuildTime -X main.fipsBuild=true" `
    -o $Output `
    .

if ($LASTEXITCODE -eq 0) {
    Write-Host ""
    Write-Host "Build complete: $Output" -ForegroundColor Green
    Write-Host ""
    Write-Host "NOTE: This binary uses standard Go crypto, not FIPS-validated crypto." -ForegroundColor Yellow
    Write-Host "For IL5/FIPS compliance on Windows, rebuild with Microsoft Go fork." -ForegroundColor Yellow
} else {
    Write-Host "Build FAILED" -ForegroundColor Red
    exit 1
}
