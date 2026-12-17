// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

//go:build windows

package hardware

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// detectGPUs on Windows tries nvidia-smi.exe first, then falls back to a
// PowerShell registry probe for AMD/Intel GPUs. The registry path
// HKLM:\SYSTEM\CurrentControlSet\Control\Class\{4d36e968-...} contains
// HardwareInformation.qwMemorySize as a uint64 of dedicated VRAM in bytes
// (correct for AMD/Intel; WMI's AdapterRAM is uint32 and caps at 4 GB,
// so it cannot represent modern cards correctly).
//
// Integrated GPUs are pre-rewritten to UMA semantics here: the registry
// value reports only the BIOS-reserved dedicated frame buffer (commonly
// 2 GB), but the GPU can dynamically allocate up to roughly half of
// system RAM. We follow the same convention used for Apple Silicon and
// set VRAMBytes = system_ram / 2 for detected iGPUs.
// detectGPUs on Windows is a layered pipeline; the first source that
// returns devices wins, others are tried as fallbacks:
//
//   1. nvidia-smi.exe (best for any NVIDIA discrete card)
//   2. Direct Go registry walk (no PowerShell, no WMI; resilient to
//      "Requested registry access is not allowed")
//   3. PowerShell + WMI (legacy path; may hang when WMI is sick)
//
// After collecting whatever the GPU sources found, applyWindowsUMA
// promotes integrated GPUs to UMA semantics.
func detectGPUs(ctx context.Context, info *HardwareInfo) ([]GPUInfo, []string) {
	var (
		gpus     []GPUInfo
		warnings []string
	)

	if nv, warn := probeNvidiaSMIWin(ctx); len(nv) > 0 {
		gpus = append(gpus, nv...)
	} else if warn != "" {
		warnings = append(warnings, warn)
	}

	// Direct Go registry probe: preferred fallback because it doesn't
	// shell out and works when WMI/PowerShell are wedged.
	regGPUs, regWarn := probeRegistryGoNative()
	for _, g := range regGPUs {
		if isDuplicateGPU(gpus, g) {
			continue
		}
		gpus = append(gpus, g)
	}
	registryFoundAny := len(regGPUs) > 0
	if regWarn != "" && !registryFoundAny {
		warnings = append(warnings, regWarn)
	}

	// PowerShell + WMI: only if registry walk didn't return anything.
	// Skipping it when the registry already worked saves ~3-5 seconds
	// of init time and avoids spurious warnings on healthy machines.
	if !registryFoundAny {
		other, warn := probeWindowsRegistryGPUs(ctx)
		for _, g := range other {
			if isDuplicateGPU(gpus, g) {
				continue
			}
			gpus = append(gpus, g)
		}
		if warn != "" {
			warnings = append(warnings, warn)
		}
	}

	if info != nil {
		applyWindowsUMA(gpus, info.RAM.TotalBytes)
	}

	if len(gpus) == 0 && len(warnings) == 0 {
		warnings = append(warnings, "no GPU detection tool succeeded; CPU-only inference assumed")
	}

	return gpus, warnings
}

// applyWindowsUMA promotes detected integrated GPUs to UMA semantics in
// place. Mutates the slice elements through index. Decision rule: a GPU
// is treated as integrated if its vendor is Intel or AMD AND its
// registry-reported VRAM is well below typical discrete-card sizes
// (< 6 GB, OR zero meaning probe failed) AND it matches known iGPU
// naming conventions.
//
// The "VRAM == 0" branch is critical: when the registry probe is
// permission-denied or WMI reports a zero AdapterRAM, we still want the
// iGPU's effective VRAM share so the user lands in Edge tier instead of
// Micro.
func applyWindowsUMA(gpus []GPUInfo, totalRAM uint64) {
	if totalRAM == 0 {
		return
	}
	const integratedVRAMCutoff = uint64(6) * (1 << 30)
	half := totalRAM / 2
	for i := range gpus {
		if !isLikelyIntegrated(gpus[i]) {
			continue
		}
		if gpus[i].VRAMBytes != 0 && gpus[i].VRAMBytes >= integratedVRAMCutoff {
			continue
		}
		gpus[i].UMA = true
		if half > gpus[i].VRAMBytes {
			gpus[i].VRAMBytes = half
		}
	}
}

// isLikelyIntegrated returns true for GPU model names that map to known
// integrated parts. Discrete cards (Intel Arc A-series, AMD Radeon RX
// dGPUs, NVIDIA GeForce/RTX) return false.
func isLikelyIntegrated(g GPUInfo) bool {
	lower := strings.ToLower(g.Model)
	switch g.Vendor {
	case "intel":
		// Discrete Intel Arc desktop GPUs are named A310, A380, A580,
		// A750, A770, A770 Limited Edition, A-Pro, B580 etc.
		discretePrefixes := []string{"arc a", "arc b", "arc pro"}
		for _, p := range discretePrefixes {
			if strings.Contains(lower, p) {
				return false
			}
		}
		// Everything else Intel is integrated (HD/UHD/Iris/Xe + Lunar
		// Lake's Arc 130/140/145 iGPUs).
		return true
	case "amd":
		// AMD APU iGPUs are typically named "AMD Radeon Graphics" or
		// "AMD Radeon (TM) Graphics" (no model number). Discrete RX/Pro
		// cards have an "rx" or "pro" or "vega" or "instinct" token.
		discreteHints := []string{"rx ", "rx-", "radeon pro", "vega", "instinct", "mi300", "mi250"}
		for _, h := range discreteHints {
			if strings.Contains(lower, h) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func probeNvidiaSMIWin(ctx context.Context) ([]GPUInfo, string) {
	if _, err := exec.LookPath("nvidia-smi.exe"); err != nil {
		if _, err := exec.LookPath("nvidia-smi"); err != nil {
			return nil, ""
		}
	}
	cmd := exec.CommandContext(ctx, "nvidia-smi",
		"--query-gpu=name,memory.total,driver_version",
		"--format=csv,noheader,nounits",
	)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Sprintf("nvidia-smi present but failed to query GPUs: %v", err)
	}
	r := csv.NewReader(strings.NewReader(string(out)))
	r.TrimLeadingSpace = true
	rows, err := r.ReadAll()
	if err != nil {
		return nil, fmt.Sprintf("nvidia-smi output parse failed: %v", err)
	}
	var gpus []GPUInfo
	for _, row := range rows {
		if len(row) < 2 {
			continue
		}
		mb, perr := strconv.ParseUint(strings.TrimSpace(row[1]), 10, 64)
		if perr != nil {
			continue
		}
		g := GPUInfo{
			Vendor:    "nvidia",
			Model:     strings.TrimSpace(row[0]),
			VRAMBytes: mb * (1 << 20),
		}
		if len(row) >= 3 {
			g.Driver = strings.TrimSpace(row[2])
		}
		gpus = append(gpus, g)
	}
	if len(gpus) == 0 {
		return nil, "nvidia-smi returned no devices"
	}
	return gpus, ""
}

// powerShellGPU is the JSON shape PowerShell emits below.
type powerShellGPU struct {
	Name       string `json:"Name"`
	VRAMBytes  uint64 `json:"VRAMBytes"`
	DriverVer  string `json:"DriverVersion"`
}

// probeWindowsRegistryGPUs uses PowerShell to enumerate display adapters
// (via WMI / CIM) and read HardwareInformation.qwMemorySize from the
// registry. Works for AMD, Intel, and discrete NVIDIA without CGO.
//
// Robustness: this script tries CIM first, falls back to WMI (older but
// often more reliable when CIM hangs), and silently swallows registry
// permission errors that have appeared in some Windows 11 builds. Even
// when both VRAM sources fail, the adapter NAME still comes back so the
// iGPU UMA promotion in applyWindowsUMA can recover useful VRAM bytes
// from system RAM.
//
// The PowerShell snippet emits a JSON array (always wrapped, even for
// one device) so Go can parse it with one json.Unmarshal call.
func probeWindowsRegistryGPUs(ctx context.Context) ([]GPUInfo, string) {
	// PowerShell GPU enumeration. Uses Get-WmiObject (works on every
	// Windows we've tested; Get-CimInstance has hung on some Windows 11
	// builds and Start-Job needs WinRM which isn't always running).
	// Tries the HKLM registry for accurate uint64 VRAM, but tolerates
	// "Requested registry access is not allowed" by falling back to
	// AdapterRAM. The iGPU UMA promotion in applyWindowsUMA then
	// recovers an accurate effective-VRAM number from system RAM.
	const ps = `
$ErrorActionPreference = 'SilentlyContinue'
$adapters = Get-WmiObject -Class Win32_VideoController -ErrorAction SilentlyContinue
if (-not $adapters) { Write-Output '[]'; exit 0 }
$result = @()
foreach ($a in $adapters) {
  if (-not $a.Name) { continue }
  $vram = 0
  try {
    $base = 'HKLM:\SYSTEM\CurrentControlSet\Control\Class\{4d36e968-e325-11ce-bfc1-08002be10318}'
    Get-ChildItem $base -ErrorAction SilentlyContinue | ForEach-Object {
      if ((Get-ItemProperty -Path $_.PSPath -Name DriverDesc -ErrorAction SilentlyContinue).DriverDesc -eq $a.Name) {
        $qm = (Get-ItemProperty -Path $_.PSPath -Name 'HardwareInformation.qwMemorySize' -ErrorAction SilentlyContinue).'HardwareInformation.qwMemorySize'
        if ($qm) { $vram = [uint64]$qm }
      }
    }
  } catch {}
  if ($vram -eq 0 -and $a.AdapterRAM) {
    try { $vram = [uint64]$a.AdapterRAM } catch {}
  }
  $result += [pscustomobject]@{
    Name = $a.Name
    VRAMBytes = $vram
    DriverVersion = $a.DriverVersion
  }
}
ConvertTo-Json -Compress -InputObject @($result)
`
	probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(probeCtx, "powershell.exe",
		"-NoProfile", "-NonInteractive", "-Command", ps)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Sprintf("PowerShell GPU probe failed: %v", err)
	}
	trimmed := strings.TrimSpace(string(out))
	if trimmed == "" || trimmed == "[]" || trimmed == "null" {
		return nil, ""
	}
	// PowerShell may emit a bare object for single-element arrays; normalize.
	if !strings.HasPrefix(trimmed, "[") {
		trimmed = "[" + trimmed + "]"
	}
	var rows []powerShellGPU
	if err := json.Unmarshal([]byte(trimmed), &rows); err != nil {
		return nil, fmt.Sprintf("PowerShell GPU JSON parse failed: %v", err)
	}
	var gpus []GPUInfo
	for _, r := range rows {
		name := strings.TrimSpace(r.Name)
		if name == "" {
			continue
		}
		// Skip Microsoft Basic Display Adapter and remote-desktop nullcards.
		lower := strings.ToLower(name)
		if strings.Contains(lower, "basic display") ||
			strings.Contains(lower, "remote display") ||
			strings.Contains(lower, "idd hdr") {
			continue
		}
		g := GPUInfo{
			Vendor:    inferVendor(name),
			Model:     name,
			VRAMBytes: r.VRAMBytes,
			Driver:    r.DriverVer,
		}
		gpus = append(gpus, g)
	}
	return gpus, ""
}

// inferVendor guesses GPU vendor from the model name.
func inferVendor(name string) string {
	lower := strings.ToLower(name)
	switch {
	case strings.Contains(lower, "nvidia"), strings.Contains(lower, "geforce"),
		strings.Contains(lower, "rtx"), strings.Contains(lower, "quadro"),
		strings.Contains(lower, "tesla"):
		return "nvidia"
	case strings.Contains(lower, "amd"), strings.Contains(lower, "radeon"),
		strings.Contains(lower, "rx ") || strings.HasPrefix(lower, "rx"):
		return "amd"
	case strings.Contains(lower, "intel"), strings.Contains(lower, "arc"),
		strings.Contains(lower, "iris"), strings.Contains(lower, "uhd"):
		return "intel"
	default:
		return "unknown"
	}
}

// isDuplicateGPU returns true if g is already present (by vendor+model).
// nvidia-smi and PowerShell both return NVIDIA cards, so this prevents
// double-counting.
func isDuplicateGPU(existing []GPUInfo, g GPUInfo) bool {
	for _, e := range existing {
		if strings.EqualFold(e.Model, g.Model) {
			return true
		}
	}
	return false
}
