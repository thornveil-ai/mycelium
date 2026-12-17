// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

//go:build linux

package hardware

import (
	"context"
	"encoding/csv"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// detectGPUs probes Linux for NVIDIA, then AMD GPUs. Both are optional.
// The returned warnings slice contains human-readable hints about what
// was tried and what failed (helpful when init's tier assignment surprises
// the user).
func detectGPUs(ctx context.Context, _ *HardwareInfo) ([]GPUInfo, []string) {
	var (
		gpus     []GPUInfo
		warnings []string
	)

	if nv, warn := probeNvidiaSMI(ctx); len(nv) > 0 {
		gpus = append(gpus, nv...)
	} else if warn != "" {
		warnings = append(warnings, warn)
	}

	if amd, warn := probeRocmSMI(ctx); len(amd) > 0 {
		gpus = append(gpus, amd...)
	} else if warn != "" {
		warnings = append(warnings, warn)
	}

	if len(gpus) == 0 && len(warnings) == 0 {
		warnings = append(warnings, "no GPU detection tool found (nvidia-smi, rocm-smi); CPU-only inference assumed")
	}

	return gpus, warnings
}

// probeNvidiaSMI runs nvidia-smi and parses CSV output. Returns nil if
// nvidia-smi is not on PATH, or returned no devices.
func probeNvidiaSMI(ctx context.Context) ([]GPUInfo, string) {
	if _, err := exec.LookPath("nvidia-smi"); err != nil {
		return nil, ""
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
			VRAMBytes: mb * (1 << 20), // MiB to bytes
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

// probeRocmSMI runs rocm-smi and parses its (annoyingly variable) output
// to extract AMD GPU model + VRAM.
//
// rocm-smi --showproductname --showmeminfo vram --json prints JSON keyed
// by card index. Each card has "Card series" / "Card model" and a VRAM
// total under "VRAM Total Memory (B)" (bytes).
func probeRocmSMI(ctx context.Context) ([]GPUInfo, string) {
	if _, err := exec.LookPath("rocm-smi"); err != nil {
		return nil, ""
	}
	cmd := exec.CommandContext(ctx, "rocm-smi", "--showproductname", "--showmeminfo", "vram", "--json")
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Sprintf("rocm-smi present but failed: %v", err)
	}
	gpus, perr := parseRocmSMIJSON(out)
	if perr != nil {
		return nil, fmt.Sprintf("rocm-smi output parse failed: %v", perr)
	}
	if len(gpus) == 0 {
		return nil, "rocm-smi returned no devices"
	}
	return gpus, ""
}
