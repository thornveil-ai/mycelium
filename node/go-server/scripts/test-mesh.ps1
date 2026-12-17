# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
# SPDX-License-Identifier: LicenseRef-Proprietary
#
# test-mesh.ps1: compile-once test runner for the mesh package.
#
# Background: every fresh `go test` invocation builds a new test binary
# in a random %TEMP% path. Windows Defender Firewall treats each new path
# as a new program and prompts for approval the first time it tries to
# bind a port -- a popup storm if you re-run tests during development.
#
# This script compiles the mesh test binary to a STABLE path
# (.testbin/mesh.test.exe). After approving once, subsequent runs reuse
# the same path and Windows does not re-prompt. Re-compilation at the
# same path also does not re-prompt (firewall rules are path-based).
#
# Usage:
#   ./scripts/test-mesh.ps1                    # build + run all mesh tests
#   ./scripts/test-mesh.ps1 -Run TestMeshE2E   # filter to a regex
#   ./scripts/test-mesh.ps1 -V                 # verbose
#   ./scripts/test-mesh.ps1 -Count 3           # repeat 3x to find flakes

[CmdletBinding()]
param(
    [string]$Run = "",
    [switch]$V,
    [int]$Count = 1,
    [string]$Pkg = "./internal/mesh"
)

$ErrorActionPreference = 'Stop'
$ScriptDir = Split-Path -Parent $MyInvocation.MyCommand.Definition
$RepoRoot  = Split-Path -Parent $ScriptDir
$BinDir    = Join-Path $RepoRoot ".testbin"
$BinPath   = Join-Path $BinDir   "mesh.test.exe"

if (-not (Test-Path $BinDir)) { New-Item -ItemType Directory -Path $BinDir -Force | Out-Null }

Write-Host "[test-mesh] compile -> $BinPath"
Push-Location $RepoRoot
try {
    & go test -c -o $BinPath $Pkg
    if ($LASTEXITCODE -ne 0) { throw "go test -c failed (exit $LASTEXITCODE)" }
} finally {
    Pop-Location
}

$args = @("-test.timeout=120s", "-test.count=$Count")
if ($V)               { $args += "-test.v" }
if ($Run -ne "")      { $args += "-test.run"; $args += $Run }

Write-Host "[test-mesh] run -> $BinPath $args"
& $BinPath @args
exit $LASTEXITCODE
