# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

<#
.SYNOPSIS
    Signs a Windows binary using an EV code signing certificate.

.DESCRIPTION
    Uses signtool.exe from the Windows SDK to apply an Authenticode signature
    with SHA-256 digest and an RFC 3161 timestamp for long-term validity.

    CERTIFICATE REQUIREMENTS:
    - Extended Validation (EV) code signing certificate is REQUIRED for
      immediate Microsoft SmartScreen reputation. Standard OV certificates
      build reputation over time and will trigger warnings initially.
    - The certificate must be installed in the Windows Certificate Store
      (typically via USB hardware token for EV certs).
    - The private key is typically stored on a FIPS 140-2 Level 2 hardware
      token (e.g., SafeNet eToken, YubiKey).

    PREREQUISITES:
    - Windows SDK installed (provides signtool.exe)
    - signtool.exe on PATH, or specify full path
    - EV certificate installed and hardware token connected
    - Network access to timestamp server

.PARAMETER BinaryPath
    Path to the .exe or .msi file to sign.

.PARAMETER CertThumbprint
    SHA-1 thumbprint of the code signing certificate in the certificate store.
    Find with: Get-ChildItem Cert:\CurrentUser\My -CodeSigningCert

.PARAMETER TimestampServer
    RFC 3161 timestamp server URL. Defaults to DigiCert's timestamp server.
    The timestamp ensures the signature remains valid after certificate expiry.

.EXAMPLE
    .\sign-windows.ps1 -BinaryPath .\rigrun.exe -CertThumbprint "A1B2C3..."

.EXAMPLE
    .\sign-windows.ps1 -BinaryPath .\dist\rigrun.msi -CertThumbprint "A1B2C3..." -TimestampServer "http://timestamp.digicert.com"
#>

[CmdletBinding()]
param(
    [Parameter(Mandatory = $true, HelpMessage = "Path to the binary to sign")]
    [ValidateScript({ Test-Path $_ })]
    [string]$BinaryPath,

    [Parameter(Mandatory = $true, HelpMessage = "SHA-1 thumbprint of the signing certificate")]
    [ValidatePattern('^[0-9A-Fa-f]{40}$')]
    [string]$CertThumbprint,

    [Parameter(Mandatory = $false, HelpMessage = "RFC 3161 timestamp server URL")]
    [string]$TimestampServer = "http://timestamp.digicert.com"
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

function Find-SignTool {
    # Check PATH first
    $signtool = Get-Command signtool.exe -ErrorAction SilentlyContinue
    if ($signtool) {
        return $signtool.Source
    }

    # Search Windows SDK locations
    $sdkPaths = @(
        "${env:ProgramFiles(x86)}\Windows Kits\10\bin\*\x64\signtool.exe",
        "${env:ProgramFiles(x86)}\Windows Kits\10\bin\x64\signtool.exe",
        "${env:ProgramFiles}\Windows Kits\10\bin\*\x64\signtool.exe"
    )

    foreach ($pattern in $sdkPaths) {
        $found = Get-Item $pattern -ErrorAction SilentlyContinue | Sort-Object FullName -Descending | Select-Object -First 1
        if ($found) {
            return $found.FullName
        }
    }

    throw "signtool.exe not found. Install the Windows SDK or add signtool.exe to PATH."
}

Write-Host "=== RigRun Windows Code Signing ===" -ForegroundColor Cyan
Write-Host "Binary:     $BinaryPath"
Write-Host "Thumbprint: $CertThumbprint"
Write-Host "Timestamp:  $TimestampServer"
Write-Host ""

# Locate signtool
$signtoolPath = Find-SignTool
Write-Host "Using signtool: $signtoolPath" -ForegroundColor Gray

# Resolve to absolute path
$BinaryPath = Resolve-Path $BinaryPath

# Sign the binary with SHA-256 digest and RFC 3161 timestamp
Write-Host "`nSigning binary..." -ForegroundColor Yellow
$signArgs = @(
    "sign",
    "/sha1", $CertThumbprint,
    "/fd", "sha256",          # SHA-256 file digest
    "/tr", $TimestampServer,  # RFC 3161 timestamp
    "/td", "sha256",          # SHA-256 timestamp digest
    "/v",                     # Verbose output
    $BinaryPath
)

$process = Start-Process -FilePath $signtoolPath -ArgumentList $signArgs -NoNewWindow -Wait -PassThru
if ($process.ExitCode -ne 0) {
    throw "Signing failed with exit code $($process.ExitCode)"
}

Write-Host "Signing succeeded." -ForegroundColor Green

# Verify the signature
Write-Host "`nVerifying signature..." -ForegroundColor Yellow
$verifyArgs = @(
    "verify",
    "/pa",        # Use default Authenticode policy
    "/v",         # Verbose
    $BinaryPath
)

$process = Start-Process -FilePath $signtoolPath -ArgumentList $verifyArgs -NoNewWindow -Wait -PassThru
if ($process.ExitCode -ne 0) {
    throw "Signature verification failed with exit code $($process.ExitCode)"
}

Write-Host "`nSignature verified successfully." -ForegroundColor Green
Write-Host "Binary is signed and timestamped: $BinaryPath" -ForegroundColor Cyan
