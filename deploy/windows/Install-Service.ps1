# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
# SPDX-License-Identifier: LicenseRef-Proprietary
#
# Install-Service.ps1: install Mycelium as a Windows service with
# STIG-aligned hardening.
#
# Run as Administrator.
#
# Usage:
#   .\deploy\windows\Install-Service.ps1
#   .\deploy\windows\Install-Service.ps1 -BinPath 'C:\Program Files\Mycelium\mycelium-node.exe'
#   .\deploy\windows\Install-Service.ps1 -Uninstall

[CmdletBinding()]
param(
    [string]$BinPath        = "C:\Program Files\Mycelium\mycelium-node.exe",
    [string]$ConfigDir      = "C:\ProgramData\Mycelium",
    [string]$ServiceName    = "MyceliumNode",
    [string]$DisplayName    = "Mycelium Mesh Node",
    [string]$Description    = "Mycelium mesh node: resilient AI inference for SOF tactical use.",
    [switch]$Uninstall
)

$ErrorActionPreference = 'Stop'

if (-not ([Security.Principal.WindowsPrincipal]([Security.Principal.WindowsIdentity]::GetCurrent())).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    throw "This script must run as Administrator."
}

if ($Uninstall) {
    $svc = Get-Service -Name $ServiceName -ErrorAction SilentlyContinue
    if ($svc) {
        if ($svc.Status -ne 'Stopped') { Stop-Service -Name $ServiceName -Force }
        sc.exe delete $ServiceName | Out-Null
        Write-Host "Removed service $ServiceName"
    }
    exit 0
}

# ----- Pre-flight checks -----

if (-not (Test-Path -LiteralPath $BinPath)) {
    throw "Binary not found at $BinPath. Install the Mycelium MSI first, or pass -BinPath."
}

# ----- Provision config dir + ACLs -----

if (-not (Test-Path -LiteralPath $ConfigDir)) {
    New-Item -ItemType Directory -Path $ConfigDir -Force | Out-Null
}

# Lock down ACLs: SYSTEM + Administrators only. No Users, no Authenticated Users, no Everyone.
$acl = New-Object System.Security.AccessControl.DirectorySecurity
$acl.SetAccessRuleProtection($true, $false)  # protected, do not inherit

$systemSid = New-Object System.Security.Principal.SecurityIdentifier 'S-1-5-18'  # NT AUTHORITY\SYSTEM
$adminSid  = New-Object System.Security.Principal.SecurityIdentifier 'S-1-5-32-544'  # BUILTIN\Administrators

$rights = [System.Security.AccessControl.FileSystemRights]::FullControl
$inherit = [System.Security.AccessControl.InheritanceFlags]::ContainerInherit -bor [System.Security.AccessControl.InheritanceFlags]::ObjectInherit
$prop   = [System.Security.AccessControl.PropagationFlags]::None
$allow  = [System.Security.AccessControl.AccessControlType]::Allow

$acl.AddAccessRule((New-Object System.Security.AccessControl.FileSystemAccessRule($systemSid, $rights, $inherit, $prop, $allow)))
$acl.AddAccessRule((New-Object System.Security.AccessControl.FileSystemAccessRule($adminSid,  $rights, $inherit, $prop, $allow)))
$acl.SetOwner($adminSid)
Set-Acl -LiteralPath $ConfigDir -AclObject $acl

Write-Host "Locked ACLs on $ConfigDir (SYSTEM + Administrators only)"

# ----- Install service -----

$svc = Get-Service -Name $ServiceName -ErrorAction SilentlyContinue
if ($svc) {
    if ($svc.Status -ne 'Stopped') { Stop-Service -Name $ServiceName -Force }
    sc.exe delete $ServiceName | Out-Null
}

# Create the service. binPath quoting follows sc.exe convention.
$args = "`"$BinPath`" start --config `"$ConfigDir\node-config.yaml`""
sc.exe create $ServiceName binPath= "$args" start= auto DisplayName= "$DisplayName" obj= "NT AUTHORITY\LocalService" | Out-Null
sc.exe description $ServiceName "$Description" | Out-Null

# Failure actions: restart on crash with backoff (1s, 5s, 30s).
sc.exe failure $ServiceName reset= 86400 actions= restart/1000/restart/5000/restart/30000 | Out-Null

# Required privileges: SeChangeNotifyPrivilege + SeServiceLogonRight (LocalService default).
sc.exe privs $ServiceName SeChangeNotifyPrivilege | Out-Null

# Sidtype: restricted (service runs with reduced token rights).
sc.exe sidtype $ServiceName restricted | Out-Null

# ----- Event Log channel -----

$logName = "Mycelium-Operational"
if (-not (Get-WinEvent -ListLog $logName -ErrorAction SilentlyContinue)) {
    New-EventLog -LogName "Mycelium" -Source $logName
    Write-Host "Created Event Log channel: $logName"
}

# ----- Windows Firewall: allow inbound on mesh ports -----

$rule = Get-NetFirewallRule -DisplayName "Mycelium Mesh Inbound" -ErrorAction SilentlyContinue
if ($null -eq $rule) {
    New-NetFirewallRule -DisplayName "Mycelium Mesh Inbound" `
        -Direction Inbound -Action Allow `
        -Protocol TCP -LocalPort 8092,8443 `
        -Profile Domain,Private `
        -Program $BinPath | Out-Null
    Write-Host "Added firewall rule: Mycelium Mesh Inbound (TCP 8092, 8443, Domain+Private only)"
}

# ----- Start service -----

Start-Service -Name $ServiceName
$svc = Get-Service -Name $ServiceName
Write-Host "Service $ServiceName installed and started (status: $($svc.Status))"
Write-Host ""
Write-Host "Verify:"
Write-Host "  Get-Service $ServiceName"
Write-Host "  Get-WinEvent -LogName $logName -MaxEvents 5"
Write-Host "  pwsh -File .\scripts\stig-check.ps1"
