// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package hardware

import (
	"strings"
)

// inferIntegratedGPUFromCPU returns a synthetic GPUInfo for the
// integrated GPU implied by the given CPU model name, or false if no
// known iGPU lineage matches.
//
// This function is the safety net for hosts where WMI / PowerShell /
// rocm-smi are sick, broken, or denied. It uses well-known CPU naming
// conventions to predict that the host has an iGPU (Intel Arc / Iris /
// UHD, AMD Radeon Graphics on a Ryzen APU, Apple M-series), then
// synthesizes VRAM bytes via the UMA convention (half of system RAM).
//
// The result is intentionally conservative:
//   - Every modern Intel laptop CPU has an iGPU; we err on the side of
//     "yes, it has one" rather than missing it.
//   - We do not attempt to predict driver version or exact iGPU name
//     beyond a generic family marker.
//   - For AMD CPUs we only synthesize when the CPU is clearly an APU
//     (Ryzen 5/7/8000G, mobile Ryzen U/HS); pure desktop Ryzen X chips
//     have no iGPU and stay GPU-less.
func inferIntegratedGPUFromCPU(cpu CPUInfo, ramBytes uint64) (GPUInfo, bool) {
	model := strings.ToLower(cpu.ModelName)
	if model == "" {
		return GPUInfo{}, false
	}

	if vendor, name, ok := classifyCPUForIGPU(model); ok {
		gpu := GPUInfo{
			Vendor: vendor,
			Model:  name,
			UMA:    true,
		}
		if ramBytes > 0 {
			gpu.VRAMBytes = ramBytes / 2
		}
		return gpu, true
	}
	return GPUInfo{}, false
}

// classifyCPUForIGPU returns the inferred iGPU vendor + model for a
// lowercased CPU name. Returns ok=false when the CPU has no known
// integrated GPU (most Intel server Xeons, AMD desktop Ryzen X SKUs,
// generic ARM).
func classifyCPUForIGPU(model string) (vendor, name string, ok bool) {
	switch {
	// Intel Core Ultra (Lunar Lake / Arrow Lake): Arc 130/140/145 iGPU.
	case strings.Contains(model, "core(tm) ultra"),
		strings.Contains(model, "core ultra"):
		return "intel", "Intel Arc Graphics (integrated, Lunar/Arrow Lake)", true

	// Intel Core 13th/14th gen (Raptor/Meteor Lake): Iris Xe / UHD.
	case (strings.Contains(model, "core(tm) i") || strings.Contains(model, "core i")) &&
		hasAnyToken(model, []string{"-13", "-14", "13900", "14900", "1370", "1470", "13700", "14700"}):
		return "intel", "Intel Iris Xe Graphics (integrated)", true

	// Generic older Intel Core (i3/i5/i7/i9 with no clear gen marker).
	case strings.Contains(model, "core(tm) i") || strings.Contains(model, "core i"):
		return "intel", "Intel UHD Graphics (integrated)", true

	// Intel Xeon W with iGPU (rare; default to no iGPU for Xeon).
	case strings.Contains(model, "xeon"):
		return "", "", false

	// AMD Ryzen mobile (U / HS / HX with iGPU).
	case strings.Contains(model, "ryzen") &&
		hasAnyToken(model, []string{" u ", "u ", "hs ", "hx ", "u3", "u4", "u5", "u7", "u9"}):
		return "amd", "AMD Radeon Graphics (integrated, Ryzen mobile)", true

	// AMD Ryzen G-suffix desktop APU (e.g. 5600G, 7700G, 8700G).
	case strings.Contains(model, "ryzen") && hasAnyToken(model, []string{"g ", "g$", "8700g", "8600g", "5700g", "5600g"}):
		return "amd", "AMD Radeon Graphics (integrated, Ryzen APU)", true

	// AMD Ryzen AI (Phoenix/Hawk/Strix Point): always has Radeon iGPU.
	case strings.Contains(model, "ryzen ai"), strings.Contains(model, "ryzen-ai"):
		return "amd", "AMD Radeon Graphics (integrated, Ryzen AI)", true

	// Apple Silicon (M1/M2/M3/M4...). Detected here so the CPU fallback
	// works on Linux ARM64 hosts running asahi-linux on Apple Silicon.
	case strings.Contains(model, "apple m"):
		return "apple", "Apple Silicon GPU (UMA)", true

	// Snapdragon X Elite (Windows on ARM laptops).
	case strings.Contains(model, "snapdragon"):
		return "qualcomm", "Adreno GPU (integrated, Snapdragon)", true
	}
	return "", "", false
}

// hasAnyToken returns true if any of needles appears in haystack.
func hasAnyToken(haystack string, needles []string) bool {
	for _, n := range needles {
		if strings.Contains(haystack, n) {
			return true
		}
	}
	return false
}
