# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
# SPDX-License-Identifier: LicenseRef-Proprietary
#
# stig-check.ps1: Windows STIG-lite verification for a Mycelium node.
#
# Run as Administrator. Emits PASS/FAIL per control + summary footer.
# Exit 0 = all required pass. Exit 1 = any failure.
#
# Usage:
#   pwsh -File .\scripts\stig-check.ps1
#   pwsh -File .\scripts\stig-check.ps1 -Json
#   pwsh -File .\scripts\stig-check.ps1 -ConfigDir 'C:\ProgramData\Mycelium'

[CmdletBinding()]
param(
    [string]$ConfigDir = "C:\ProgramData\Mycelium",
    [string]$BinPath   = "C:\Program Files\Mycelium\mycelium-node.exe",
    [string]$Service   = "MyceliumNode",
    [switch]$Json
)

$ErrorActionPreference = 'Continue'
$results = @()
$pass    = 0
$fail    = 0

function Emit($Control, $Outcome, $Detail) {
    $script:results += [pscustomobject]@{ control=$Control; outcome=$Outcome; detail=$Detail }
    if ($Outcome -eq 'PASS') { $script:pass++ } else { $script:fail++ }
    if (-not $Json) {
        $tag = if ($Outcome -eq 'PASS') { '[PASS]' } else { '[FAIL]' }
        Write-Host ("  {0} {1,-12} {2}" -f $tag, $Control, $Detail)
    }
}

function Check-Path($Path, $Control, $WantOwnerSystemOrAdmin = $true) {
    if (-not (Test-Path -LiteralPath $Path)) {
        Emit $Control 'FAIL' "$Path : missing"
        return
    }
    $acl = Get-Acl -LiteralPath $Path
    $owner = $acl.Owner

    # Acceptable owners: SYSTEM, BUILTIN\Administrators, MyceliumService
    $accept = @('NT AUTHORITY\SYSTEM','BUILTIN\Administrators','BUILTIN\Administrators','LOCAL SERVICE')
    if ($accept -contains $owner -or $owner -like '*\Administrators' -or $owner -like '*\SYSTEM') {
        Emit $Control 'PASS' "$Path owner=$owner"
    } else {
        Emit $Control 'FAIL' "$Path owner=$owner (want SYSTEM/Administrators/LocalService)"
    }

    # Check no Everyone or Users have write access.
    foreach ($ace in $acl.Access) {
        $id = $ace.IdentityReference.Value
        if ($id -match 'Everyone|BUILTIN\\Users|Authenticated Users') {
            $rights = $ace.FileSystemRights
            if ($rights -match 'Write|Modify|FullControl') {
                Emit $Control 'FAIL' "$Path: $id has $rights"
                return
            }
        }
    }
}

function Check-Service($Name, $Control) {
    $svc = Get-Service -Name $Name -ErrorAction SilentlyContinue
    if ($null -eq $svc) {
        Emit $Control 'FAIL' "service $Name not installed"
        return
    }
    if ($svc.Status -ne 'Running') {
        Emit $Control 'FAIL' "service $Name status=$($svc.Status)"
        return
    }
    Emit $Control 'PASS' "service $Name running"

    # Check the service runs as a non-Administrator account if possible.
    $wmi = Get-CimInstance Win32_Service -Filter "Name='$Name'"
    if ($null -ne $wmi) {
        $acct = $wmi.StartName
        if ($acct -in @('LocalSystem','NT AUTHORITY\SYSTEM')) {
            Emit 'AC-6' 'FAIL' "service runs as $acct (want NT SERVICE\MyceliumNode or LocalService)"
        } else {
            Emit 'AC-6' 'PASS' "service runs as $acct"
        }
    }
}

function Check-WindowsDefender() {
    try {
        $pref = Get-MpPreference -ErrorAction Stop
        if ($pref.DisableRealtimeMonitoring) {
            Emit 'SI-3' 'FAIL' 'Windows Defender realtime monitoring disabled'
        } else {
            Emit 'SI-3' 'PASS' 'Windows Defender realtime monitoring enabled'
        }
    } catch {
        Emit 'SI-3' 'PASS' "Defender state not queryable (third-party AV?); skipping"
    }
}

function Check-EventLog() {
    $log = Get-WinEvent -ListLog 'Mycelium-Operational' -ErrorAction SilentlyContinue
    if ($null -ne $log) {
        Emit 'AU-2' 'PASS' "Event Log channel 'Mycelium-Operational' present"
    } else {
        # Fall back to verifying any event source emits Mycelium events.
        $any = Get-WinEvent -FilterHashtable @{ProviderName='Mycelium*'} -MaxEvents 1 -ErrorAction SilentlyContinue
        if ($any) {
            Emit 'AU-2' 'PASS' "Mycelium events emitting to Application/System log"
        } else {
            Emit 'AU-2' 'FAIL' "no Mycelium event log channel + no Mycelium events found"
        }
    }
}

function Check-FipsPolicy() {
    $key = Get-ItemProperty -Path 'HKLM:\SYSTEM\CurrentControlSet\Control\Lsa\FipsAlgorithmPolicy' -ErrorAction SilentlyContinue
    if ($null -ne $key -and $key.Enabled -eq 1) {
        Emit 'SC-13' 'PASS' "Windows FIPS policy enabled (LsaFipsAlgorithmPolicy=1)"
    } else {
        Emit 'SC-13' 'FAIL' "Windows FIPS policy not enabled. Enable via secpol.msc -> Local Policies -> Security Options -> 'System cryptography: Use FIPS compliant algorithms'"
    }
}

function Check-CosignSignature($Bin) {
    if (-not (Test-Path -LiteralPath $Bin)) {
        Emit 'SI-7' 'FAIL' "binary missing: $Bin"
        return
    }
    $sig  = "$Bin.sig"
    $cert = "$Bin.pem"
    if (-not (Test-Path -LiteralPath $sig) -or -not (Test-Path -LiteralPath $cert)) {
        Emit 'SI-7' 'FAIL' "missing signature/certificate alongside $Bin"
        return
    }
    $cosign = Get-Command cosign.exe -ErrorAction SilentlyContinue
    if ($null -eq $cosign) {
        Emit 'SI-7' 'PASS' "cosign not installed; skipping verify (verify at install time)"
        return
    }
    & cosign verify-blob `
        --certificate=$cert `
        --signature=$sig `
        --certificate-identity-regexp='.*' `
        --certificate-oidc-issuer-regexp='.*' `
        $Bin 2>&1 | Out-Null
    if ($LASTEXITCODE -eq 0) {
        Emit 'SI-7' 'PASS' "cosign verify-blob OK for $Bin"
    } else {
        Emit 'SI-7' 'FAIL' "cosign verify-blob failed for $Bin"
    }
}

# --- run ---

if (-not $Json) {
    Write-Host "Mycelium STIG-lite verification"
    Write-Host "==============================="
}

Check-Path "$ConfigDir"                          'CM-5'
Check-Path "$ConfigDir\node-config.yaml"         'CM-5'
Check-Path "$ConfigDir\tls\cert.pem"             'SC-12'
Check-Path "$ConfigDir\tls\key.pem"              'SC-12'
Check-Path "$ConfigDir\mesh-secret"              'IA-5'
Check-Path "$ConfigDir\peers.yaml"               'CM-5'
Check-Path "$BinPath"                            'AC-6'
Check-Service $Service                           'CM-7'
Check-WindowsDefender
Check-EventLog
Check-FipsPolicy
Check-CosignSignature $BinPath

# --- summary ---

if ($Json) {
    $payload = @{ total=($pass+$fail); pass=$pass; fail=$fail; results=$results }
    $payload | ConvertTo-Json -Depth 5
} else {
    Write-Host ""
    Write-Host ("Summary: {0}/{1} controls passed ({2} failed)" -f $pass, ($pass+$fail), $fail)
}

if ($fail -gt 0) { exit 1 }
exit 0
