# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

<#
.SYNOPSIS
    Silent installation script for RigRun TUI via SCCM/Intune deployment.
.DESCRIPTION
    Installs RigRun TUI binary, applies the appropriate configuration profile
    based on the deployment security level, creates Start Menu shortcuts,
    and registers the application in Add/Remove Programs.
.PARAMETER InstallDir
    Installation directory. Default: C:\Program Files\RigRun
.PARAMETER ConfigLevel
    Security profile: unclassified, cui, or secret. Default: unclassified
.PARAMETER SourceDir
    Source directory with binary and configs. Default: script parent dir.
.NOTES
    Exit Codes: 0=Success, 1603=Fatal error
    Author: Thornveil LLC / Jesse Morgan
    License: LicenseRef-Proprietary
#>
[CmdletBinding()]
param(
    [string]$InstallDir = "C:\Program Files\RigRun",
    [ValidateSet("unclassified","cui","secret")]
    [string]$ConfigLevel = "unclassified",
    [string]$SourceDir = ""
)
Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"
$AppName = "RigRun"
$AppVersion = "1.0.0"
$AppPublisher = "Thornveil LLC"
$BinaryName = "rigrun.exe"
$UninstallRegPath = "HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\RigRun"
$SystemConfigDir = Join-Path $env:PROGRAMDATA "rigrun"
$StartMenuDir = Join-Path $env:ProgramData "Microsoft\Windows\Start Menu\Programs"
$LogDir = Join-Path $env:PROGRAMDATA "rigrun\logs"
$LogFile = Join-Path $LogDir ("install-" + (Get-Date -Format "yyyyMMdd-HHmmss") + ".log")
function Write-Log {
    param([string]$Message, [string]$Level = "INFO")
    $ts = Get-Date -Format "yyyy-MM-dd HH:mm:ss"
    $entry = "[$ts] [$Level] $Message"
    if (-not (Test-Path $LogDir)) { New-Item -ItemType Directory -Path $LogDir -Force | Out-Null }
    Add-Content -Path $LogFile -Value $entry
    if ($Level -eq "ERROR") { Write-Error $Message } else { Write-Verbose $Message }
}
function Test-AdminPrivileges {
    $id = [Security.Principal.WindowsIdentity]::GetCurrent()
    $p = New-Object Security.Principal.WindowsPrincipal($id)
    return $p.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
}
function Resolve-SourceDirectory {
    if ($SourceDir -ne "") { return $SourceDir }
    return Split-Path -Parent $PSScriptRoot
}
function Install-Binary {
    param([string]$Source, [string]$Dest)
    Write-Log "Installing binary to $Dest"
    if (-not (Test-Path $Dest)) { New-Item -ItemType Directory -Path $Dest -Force | Out-Null }
    $src = Join-Path $Source $BinaryName
    $dst = Join-Path $Dest $BinaryName
    if (-not (Test-Path $src)) { Write-Log "Binary not found: $src" -Level ERROR; return $false }
    Copy-Item -Path $src -Destination $dst -Force
    Write-Log "Binary installed: $dst"
    return $true
}
function Install-Config {
    param([string]$Source, [string]$Level)
    Write-Log "Installing $Level config profile"
    if (-not (Test-Path $SystemConfigDir)) { New-Item -ItemType Directory -Path $SystemConfigDir -Force | Out-Null }
    $cf = "config-$Level.toml"
    $src = Join-Path $Source "configs\$cf"
    $dst = Join-Path $SystemConfigDir "config.toml"
    if (-not (Test-Path $src)) { $src = Join-Path $Source $cf }
    if (-not (Test-Path $src)) { Write-Log "Config not found: $cf" -Level ERROR; return $false }
    Copy-Item -Path $src -Destination $dst -Force
    Write-Log "Config installed: $dst (profile: $Level)"
    if ($Level -ne "unclassified") {
        try {
            $acl = Get-Acl $SystemConfigDir
            $acl.SetAccessRuleProtection($true, $false)
            $ar = New-Object System.Security.AccessControl.FileSystemAccessRule("BUILTIN\Administrators","FullControl","ContainerInherit,ObjectInherit","None","Allow")
            $sr = New-Object System.Security.AccessControl.FileSystemAccessRule("NT AUTHORITY\SYSTEM","FullControl","ContainerInherit,ObjectInherit","None","Allow")
            $ur = New-Object System.Security.AccessControl.FileSystemAccessRule("BUILTIN\Users","ReadAndExecute","ContainerInherit,ObjectInherit","None","Allow")
            $acl.AddAccessRule($ar); $acl.AddAccessRule($sr); $acl.AddAccessRule($ur)
            Set-Acl $SystemConfigDir $acl
            Write-Log "Restrictive ACL applied"
        } catch { Write-Log "Warning: ACL failed: $_" -Level WARN }
    }
    return $true
}
function New-StartMenuShortcut {
    param([string]$TargetPath)
    Write-Log "Creating Start Menu shortcut"
    $sp = Join-Path $StartMenuDir "$AppName.lnk"
    $sh = New-Object -ComObject WScript.Shell
    $sc = $sh.CreateShortcut($sp)
    $sc.TargetPath = $TargetPath
    $sc.WorkingDirectory = Split-Path $TargetPath
    $sc.Description = "RigRun - Intelligent RAG Terminal"
    $sc.Save()
    Write-Log "Shortcut created: $sp"
}
function Register-Application {
    param([string]$InstallPath)
    Write-Log "Registering in Add/Remove Programs"
    $bp = Join-Path $InstallPath $BinaryName
    if (-not (Test-Path $UninstallRegPath)) { New-Item -Path $UninstallRegPath -Force | Out-Null }
    New-ItemProperty -Path $UninstallRegPath -Name DisplayName -Value $AppName -PropertyType String -Force | Out-Null
    New-ItemProperty -Path $UninstallRegPath -Name DisplayVersion -Value $AppVersion -PropertyType String -Force | Out-Null
    New-ItemProperty -Path $UninstallRegPath -Name Publisher -Value $AppPublisher -PropertyType String -Force | Out-Null
    New-ItemProperty -Path $UninstallRegPath -Name InstallLocation -Value $InstallPath -PropertyType String -Force | Out-Null
    New-ItemProperty -Path $UninstallRegPath -Name DisplayIcon -Value $bp -PropertyType String -Force | Out-Null
    New-ItemProperty -Path $UninstallRegPath -Name NoModify -Value 1 -PropertyType DWORD -Force | Out-Null
    New-ItemProperty -Path $UninstallRegPath -Name NoRepair -Value 1 -PropertyType DWORD -Force | Out-Null
    $sz = 0; if (Test-Path $bp) { $sz = [math]::Round((Get-Item $bp).Length / 1024) }
    New-ItemProperty -Path $UninstallRegPath -Name EstimatedSize -Value $sz -PropertyType DWORD -Force | Out-Null
    $mp = [Environment]::GetEnvironmentVariable("Path", "Machine")
    if ($mp -notlike "*$InstallPath*") {
        [Environment]::SetEnvironmentVariable("Path", "$mp;$InstallPath", "Machine")
        Write-Log "Added $InstallPath to system PATH"
    }
    Write-Log "Application registered"
}
try {
    Write-Log "=== RigRun Installation Started ==="
    Write-Log "Config Level: $ConfigLevel"
    Write-Log "Install Dir: $InstallDir"
    if (-not (Test-AdminPrivileges)) { Write-Log "Requires admin privileges" -Level ERROR; exit 1603 }
    $rsrc = Resolve-SourceDirectory
    Write-Log "Source: $rsrc"
    if (-not (Install-Binary -Source $rsrc -Dest $InstallDir)) { Write-Log "Binary install failed" -Level ERROR; exit 1603 }
    if (-not (Install-Config -Source $rsrc -Level $ConfigLevel)) { Write-Log "Config install failed" -Level ERROR; exit 1603 }
    $bin = Join-Path $InstallDir $BinaryName
    New-StartMenuShortcut -TargetPath $bin
    Register-Application -InstallPath $InstallDir
    Write-Log "=== RigRun Installation Completed ==="
    exit 0
} catch {
    Write-Log "Fatal error: $_" -Level ERROR
    Write-Log $_.ScriptStackTrace -Level ERROR
    exit 1603
}
