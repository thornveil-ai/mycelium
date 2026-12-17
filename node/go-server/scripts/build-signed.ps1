# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
# SPDX-License-Identifier: LicenseRef-Proprietary
#
# build-signed.ps1: local reproducible build + cosign signature + SBOM.
#
# Mirrors the .github/workflows/release.yml build/sign/sbom logic so
# developers can produce a release-equivalent artifact without pushing a
# tag. Uses cosign keyless signing if available; falls back to "no
# signature" with a clear warning when cosign is not on PATH.
#
# Usage:
#   .\scripts\build-signed.ps1                          # current platform, dev tag
#   .\scripts\build-signed.ps1 -Os linux -Arch amd64
#   .\scripts\build-signed.ps1 -Version v1.0.0
#   .\scripts\build-signed.ps1 -SkipSign                # skip cosign step
#   .\scripts\build-signed.ps1 -SkipSBOM                # skip SBOM step

[CmdletBinding()]
param(
    [string]$Os      = "",
    [string]$Arch    = "",
    [string]$Version = "v0.0.0-dev",
    [string]$Out     = "",
    [switch]$SkipSign,
    [switch]$SkipSBOM
)

$ErrorActionPreference = 'Stop'
$ScriptDir = Split-Path -Parent $MyInvocation.MyCommand.Definition
$RepoRoot  = Split-Path -Parent $ScriptDir

if ($Os -eq "")   { $Os   = if ($IsLinux) {"linux"} elseif ($IsMacOS) {"darwin"} else {"windows"} }
if ($Arch -eq "") { $Arch = "amd64" }

$ext = ""
if ($Os -eq "windows") { $ext = ".exe" }

if ($Out -eq "") { $Out = Join-Path $RepoRoot "dist" }
if (-not (Test-Path $Out)) { New-Item -ItemType Directory -Path $Out -Force | Out-Null }

$BinName = "mycelium-node-$Os-$Arch$ext"
$BinPath = Join-Path $Out $BinName

Write-Host "[build-signed] target  = $Os/$Arch -> $BinPath"
Write-Host "[build-signed] version = $Version"

# Reproducible build flags. -trimpath strips absolute paths; -buildvcs=false
# avoids embedding local VCS state; -buildid= clears the non-deterministic
# build id; -X main.version= pins the semantic version into the binary.
$ldflags = "-s -w -buildid= -X main.version=$Version"
$env:GOOS    = $Os
$env:GOARCH  = $Arch
$env:CGO_ENABLED = "0"

Push-Location (Join-Path $RepoRoot "node\go-server")
try {
    & go build -trimpath -buildvcs=false -ldflags $ldflags -o $BinPath ./cmd/mesh-node
    if ($LASTEXITCODE -ne 0) { throw "go build failed (exit $LASTEXITCODE)" }
} finally {
    Pop-Location
}

# SHA-256
$sha = (Get-FileHash -Algorithm SHA256 $BinPath).Hash.ToLower()
"$sha  $BinName" | Out-File -Encoding ascii (Join-Path $Out "$BinName.sha256")
Write-Host "[build-signed] sha256  = $sha"

# CycloneDX SBOM
if (-not $SkipSBOM) {
    $sbom = Get-Command cyclonedx-gomod -ErrorAction SilentlyContinue
    if ($null -eq $sbom) {
        Write-Warning "cyclonedx-gomod not on PATH; skipping SBOM. Install with: go install github.com/CycloneDX/cyclonedx-gomod/cmd/cyclonedx-gomod@latest"
    } else {
        Push-Location (Join-Path $RepoRoot "node\go-server")
        try {
            & cyclonedx-gomod app -main ./cmd/mesh-node -output (Join-Path $Out "$BinName.cdx.json") -json
            if ($LASTEXITCODE -ne 0) { throw "cyclonedx-gomod failed (exit $LASTEXITCODE)" }
            Write-Host "[build-signed] sbom    = $BinName.cdx.json"
        } finally {
            Pop-Location
        }
    }
}

# cosign keyless signing
if (-not $SkipSign) {
    $cosign = Get-Command cosign -ErrorAction SilentlyContinue
    if ($null -eq $cosign) {
        Write-Warning "cosign not on PATH; skipping signature. Install from https://github.com/sigstore/cosign/releases"
    } else {
        $sig = Join-Path $Out "$BinName.sig"
        $crt = Join-Path $Out "$BinName.pem"
        & cosign sign-blob --yes --output-signature $sig --output-certificate $crt $BinPath
        if ($LASTEXITCODE -ne 0) { throw "cosign sign-blob failed (exit $LASTEXITCODE)" }
        Write-Host "[build-signed] sig     = $BinName.sig"
        Write-Host "[build-signed] cert    = $BinName.pem"
    }
}

Write-Host "[build-signed] done."
