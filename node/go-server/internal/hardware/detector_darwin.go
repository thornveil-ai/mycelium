// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

//go:build darwin

package hardware

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// detectGPUs on macOS runs `system_profiler SPDisplaysDataType -json` and
// parses the result. Apple Silicon GPUs report no dedicated VRAM (UMA),
// so for those we synthesize VRAMBytes = system_ram / 2 per the project
// convention (see plan: "Apple Silicon UMA: count 50% of system RAM as
// effective VRAM").
//
// Discrete GPUs on Intel Macs (older AMD Radeon Pro etc.) report VRAM
// in MiB or GiB strings under the "spdisplays_vram" key, which we parse.
func detectGPUs(ctx context.Context, info *HardwareInfo) ([]GPUInfo, []string) {
	cmd := exec.CommandContext(ctx, "system_profiler", "SPDisplaysDataType", "-json")
	out, err := cmd.Output()
	if err != nil {
		return nil, []string{fmt.Sprintf("system_profiler failed: %v", err)}
	}

	var doc struct {
		SPDisplays []displaysGPU `json:"SPDisplaysDataType"`
	}
	if uerr := json.Unmarshal(out, &doc); uerr != nil {
		return nil, []string{fmt.Sprintf("system_profiler JSON parse failed: %v", uerr)}
	}

	systemRAM := uint64(0)
	if info != nil {
		systemRAM = info.RAM.TotalBytes
	}

	var gpus []GPUInfo
	for _, d := range doc.SPDisplays {
		name := strings.TrimSpace(d.Name)
		if name == "" {
			name = strings.TrimSpace(d.Model)
		}
		if name == "" {
			continue
		}

		vendor := apple
		uma := false
		var vram uint64

		switch {
		case isAppleSiliconGPU(d):
			vendor = apple
			uma = true
			vram = systemRAM / 2
		case strings.Contains(strings.ToLower(d.Vendor), "amd"),
			strings.Contains(strings.ToLower(name), "radeon"):
			vendor = "amd"
			vram = parseDarwinVRAM(d.VRAM)
		case strings.Contains(strings.ToLower(d.Vendor), "nvidia"),
			strings.Contains(strings.ToLower(name), "geforce"):
			vendor = "nvidia"
			vram = parseDarwinVRAM(d.VRAM)
		case strings.Contains(strings.ToLower(d.Vendor), "intel"),
			strings.Contains(strings.ToLower(name), "intel"):
			vendor = "intel"
			vram = parseDarwinVRAM(d.VRAM)
		default:
			vendor = "unknown"
			vram = parseDarwinVRAM(d.VRAM)
		}

		gpus = append(gpus, GPUInfo{
			Vendor:    vendor,
			Model:     name,
			VRAMBytes: vram,
			UMA:       uma,
		})
	}

	return gpus, nil
}

const apple = "apple"

// displaysGPU is a partial representation of system_profiler's per-GPU
// JSON record. Field names match the keys system_profiler emits.
type displaysGPU struct {
	Name      string `json:"_name"`
	Model     string `json:"sppci_model"`
	Vendor    string `json:"spdisplays_vendor"`
	VRAM      string `json:"spdisplays_vram"`
	VRAMShare string `json:"spdisplays_vram_shared"`
	Cores     string `json:"sppci_cores"`
	BusType   string `json:"sppci_bus"`
}

// isAppleSiliconGPU detects the integrated GPU on M-series Macs. Apple
// Silicon GPUs report vendor "sppci_vendor_Apple" and a non-empty
// "spdisplays_vram_shared" indicating UMA.
func isAppleSiliconGPU(d displaysGPU) bool {
	if strings.Contains(strings.ToLower(d.Vendor), "apple") {
		return true
	}
	if d.VRAMShare != "" {
		return true
	}
	lower := strings.ToLower(d.Name + " " + d.Model)
	return strings.HasPrefix(lower, "apple m")
}

// parseDarwinVRAM converts strings like "8 GB", "8192 MB", "16384 MB",
// "8 GiB" into bytes. Returns 0 if the string cannot be parsed.
func parseDarwinVRAM(s string) uint64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	parts := strings.Fields(s)
	if len(parts) == 0 {
		return 0
	}
	num, err := strconv.ParseFloat(strings.ReplaceAll(parts[0], ",", ""), 64)
	if err != nil {
		return 0
	}
	unit := ""
	if len(parts) >= 2 {
		unit = strings.ToUpper(parts[1])
	}
	switch unit {
	case "TB", "TIB":
		return uint64(num * float64(1<<40))
	case "GB", "GIB":
		return uint64(num * float64(1<<30))
	case "MB", "MIB", "":
		// Default to MB if no unit (system_profiler historic behavior).
		return uint64(num * float64(1<<20))
	case "KB", "KIB":
		return uint64(num * float64(1<<10))
	default:
		return uint64(num * float64(1<<20))
	}
}
