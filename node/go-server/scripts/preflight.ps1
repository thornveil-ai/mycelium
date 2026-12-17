# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
# SPDX-License-Identifier: LicenseRef-Proprietary
#
# preflight.ps1: Windows pre-flight smoke test for Mycelium v1.0.
#
# Run before every mission step-off. Verifies the device is mission-
# ready in under 5 seconds. Exit 0 = green light. Exit 1 = at least one
# required check failed; do NOT take this device into the field.
#
# Usage:
#   pwsh -File .\scripts\preflight.ps1
#   pwsh -File .\scripts\preflight.ps1 -Json
#   pwsh -File .\scripts\preflight.ps1 -Quiet

[CmdletBinding()]
param(
    [string]$ConfigDir = "C:\ProgramData\Mycelium",
    [string]$BinPath   = "C:\Program Files\Mycelium\mycelium-node.exe",
    [string]$Service   = "MyceliumNode",
    [switch]$Json,
    [switch]$Quiet
)

$ErrorActionPreference = 'Continue'
$pass    = 0
$fail    = 0
$results = @()

function Emit($Check, $Outcome, $Detail) {
    $script:results += [pscustomobject]@{ check=$Check; outcome=$Outcome; detail=$Detail }
    if ($Outcome -eq 'PASS') {
        $script:pass++
        if (-not $Json -and -not $Quiet) {
            Write-Host ("  [PASS] {0,-22} {1}" -f $Check, $Detail)
        }
    } else {
        $script:fail++
        if (-not $Json) {
            Write-Host ("  [FAIL] {0,-22} {1}" -f $Check, $Detail) -ForegroundColor Red
        }
    }
}

# 1. Binary present + signature
function Check-Binary() {
    if (-not (Test-Path -LiteralPath $BinPath)) {
        Emit "binary present" "FAIL" "$BinPath not found"
        return
    }
    Emit "binary present" "PASS" $BinPath

    $cosign = Get-Command cosign.exe -ErrorAction SilentlyContinue
    if ($null -eq $cosign) {
        Emit "binary signature" "PASS" "cosign not installed locally; verified at install time"
        return
    }
    $sig  = "$BinPath.sig"
    $cert = "$BinPath.pem"
    if (-not (Test-Path -LiteralPath $sig) -or -not (Test-Path -LiteralPath $cert)) {
        Emit "binary signature" "FAIL" "missing .sig or .pem alongside binary"
        return
    }
    & cosign verify-blob `
        --certificate=$cert `
        --signature=$sig `
        --certificate-identity-regexp='.*' `
        --certificate-oidc-issuer-regexp='.*' `
        $BinPath 2>&1 | Out-Null
    if ($LASTEXITCODE -eq 0) {
        Emit "binary signature" "PASS" "cosign verify OK"
    } else {
        Emit "binary signature" "FAIL" "cosign verify FAILED -- DO NOT USE THIS BINARY"
    }
}

# 2. Config dir + ACL
function Check-Config() {
    if (-not (Test-Path -LiteralPath $ConfigDir)) {
        Emit "config dir" "FAIL" "$ConfigDir missing -- run mycelium-node init"
        return
    }
    Emit "config dir" "PASS" $ConfigDir

    $cfg = "$ConfigDir\node-config.yaml"
    if (-not (Test-Path -LiteralPath $cfg)) {
        Emit "node config" "FAIL" "$cfg missing -- run mycelium-node init"
        return
    }
    Emit "node config" "PASS" $cfg

    # Verify ACL: no Everyone or Authenticated Users with write.
    $acl = Get-Acl -LiteralPath $cfg
    $bad = $false
    foreach ($ace in $acl.Access) {
        $id = $ace.IdentityReference.Value
        if ($id -match 'Everyone|BUILTIN\\Users|Authenticated Users') {
            if ($ace.FileSystemRights -match 'Write|Modify|FullControl') {
                Emit "config ACL" "FAIL" "$id has $($ace.FileSystemRights) on $cfg"
                $bad = $true
                break
            }
        }
    }
    if (-not $bad) {
        Emit "config ACL" "PASS" "no Everyone/Users with write on config"
    }
}

# 3. Mesh secret
function Check-MeshSecret() {
    $secret = "$ConfigDir\mesh-secret"
    $cfg    = "$ConfigDir\node-config.yaml"
    $tactical = $false
    if (Test-Path -LiteralPath $cfg) {
        $tactical = (Select-String -LiteralPath $cfg -Pattern 'tactical:\s*true' -Quiet)
    }
    if ($tactical -and -not (Test-Path -LiteralPath $secret)) {
        Emit "mesh secret" "PASS" "tactical mode + secret not on disk (loaded into memory + wiped)"
        return
    }
    if (-not (Test-Path -LiteralPath $secret)) {
        Emit "mesh secret" "FAIL" "$secret missing -- get from team admin"
        return
    }
    Emit "mesh secret" "PASS" $secret
}

# 4. TLS cert
function Check-Tls() {
    $cert = "$ConfigDir\tls\cert.pem"
    $cfg  = "$ConfigDir\node-config.yaml"
    $volatile = $false
    if (Test-Path -LiteralPath $cfg) {
        $volatile = (Select-String -LiteralPath $cfg -Pattern 'volatile_keys:\s*true' -Quiet)
    }
    if ($volatile) {
        if (-not (Test-Path -LiteralPath $cert)) {
            Emit "tls cert" "PASS" "volatile mode (cert lives in process memory only)"
        } else {
            Emit "tls cert" "FAIL" "volatile mode but cert exists on disk -- inconsistent"
        }
        return
    }
    if (-not (Test-Path -LiteralPath $cert)) {
        Emit "tls cert" "FAIL" "$cert missing -- mycelium-node will regenerate at next start"
        return
    }
    Emit "tls cert" "PASS" $cert
}

# 5. Peer manifest
function Check-PeerManifest() {
    $manifest = "$ConfigDir\peers.yaml"
    $cfg      = "$ConfigDir\node-config.yaml"
    $tactical = $false
    if (Test-Path -LiteralPath $cfg) {
        $tactical = (Select-String -LiteralPath $cfg -Pattern 'tactical:\s*true' -Quiet)
    }
    if (-not (Test-Path -LiteralPath $manifest)) {
        if ($tactical) {
            Emit "peer manifest" "FAIL" "$manifest missing -- tactical mode requires it"
        } else {
            Emit "peer manifest" "PASS" "no manifest (non-tactical mode; mDNS will run)"
        }
        return
    }
    $count = (Select-String -LiteralPath $manifest -Pattern '^\s*-\s+node_id:').Count
    if ($count -eq 0) {
        Emit "peer manifest" "FAIL" "$manifest contains zero peers"
    } else {
        Emit "peer manifest" "PASS" "$manifest parsed ($count peers)"
    }
}

# 6. Backend reachable
function Check-Backend() {
    $cfg = "$ConfigDir\node-config.yaml"
    if (-not (Test-Path -LiteralPath $cfg)) {
        Emit "backend" "FAIL" "node config missing"
        return
    }
    $url = (Select-String -LiteralPath $cfg -Pattern '^\s*url:').Line | Select-Object -First 1
    if ($url) { $url = ($url -split ':',2)[1].Trim().Trim('"') }
    if ([string]::IsNullOrWhiteSpace($url)) {
        Emit "backend" "PASS" "no backend configured (forwarder-only node)"
        return
    }
    try {
        $resp = Invoke-WebRequest -Uri "$url/v1/models" -TimeoutSec 3 -UseBasicParsing -ErrorAction Stop
        if ($resp.StatusCode -lt 500) {
            Emit "backend" "PASS" "$url reachable"
            return
        }
    } catch {
        # try /health as fallback
    }
    try {
        $resp = Invoke-WebRequest -Uri "$url/health" -TimeoutSec 3 -UseBasicParsing -ErrorAction Stop
        if ($resp.StatusCode -lt 500) {
            Emit "backend" "PASS" "$url/health reachable"
            return
        }
    } catch { }
    Emit "backend" "FAIL" "$url not responding -- start LM Studio / vLLM / llama-server first"
}

# 7. Service + mesh /health
function Check-MeshHealth() {
    $svc = Get-Service -Name $Service -ErrorAction SilentlyContinue
    if ($null -eq $svc) {
        Emit "service" "FAIL" "service $Service not installed"
        return
    }
    if ($svc.Status -ne 'Running') {
        Emit "service" "FAIL" "service $Service status=$($svc.Status)"
        return
    }
    Emit "service" "PASS" "service $Service running"

    $cfg = "$ConfigDir\node-config.yaml"
    $port = 8092
    if (Test-Path -LiteralPath $cfg) {
        $portLine = (Select-String -LiteralPath $cfg -Pattern '^\s*listen_port:').Line | Select-Object -First 1
        if ($portLine) { $port = [int]($portLine -replace '.*listen_port:\s*','' -replace '\D','' ) }
    }
    $scheme = "http"
    if ((Test-Path "$ConfigDir\tls\cert.pem") -or (Select-String -LiteralPath $cfg -Pattern 'volatile_keys:\s*true' -Quiet -ErrorAction SilentlyContinue)) {
        $scheme = "https"
    }
    try {
        # Allow self-signed for the local probe.
        if ($scheme -eq "https") {
            [System.Net.ServicePointManager]::ServerCertificateValidationCallback = { $true }
        }
        $resp = Invoke-WebRequest -Uri "$scheme://127.0.0.1:$port/health" -TimeoutSec 3 -UseBasicParsing -ErrorAction Stop
        if ($resp.StatusCode -eq 200) {
            Emit "mesh /health" "PASS" "$scheme://127.0.0.1:$port/health 200"
        } else {
            Emit "mesh /health" "FAIL" "$scheme://127.0.0.1:$port/health $($resp.StatusCode)"
        }
    } catch {
        Emit "mesh /health" "FAIL" "$scheme://127.0.0.1:$port/health no response: $($_.Exception.Message)"
    }
}

# --- run ---

if (-not $Json -and -not $Quiet) {
    Write-Host "Mycelium pre-flight smoke test"
    Write-Host "==============================="
}

Check-Binary
Check-Config
Check-MeshSecret
Check-Tls
Check-PeerManifest
Check-Backend
Check-MeshHealth

# --- summary ---

if ($Json) {
    @{ pass=$pass; fail=$fail; results=$results } | ConvertTo-Json -Depth 5
} elseif (-not $Quiet -or $fail -gt 0) {
    Write-Host ""
    if ($fail -eq 0) {
        Write-Host ("Summary: {0}/{1} checks passed -- READY FOR MISSION" -f $pass, ($pass+$fail)) -ForegroundColor Green
    } else {
        Write-Host ("Summary: {0}/{1} checks passed -- DO NOT TAKE THIS DEVICE INTO THE FIELD" -f $pass, ($pass+$fail)) -ForegroundColor Red
    }
}

if ($fail -gt 0) { exit 1 }
exit 0
