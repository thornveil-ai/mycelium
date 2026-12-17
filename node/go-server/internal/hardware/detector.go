// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package hardware detects the host's CPU, RAM, GPU, and OS, then exposes
// a HardwareInfo summary used by the nodeconfig + recommender packages to
// auto-assign a Mycelium hardware tier and a default LLM recommendation.
//
// Detection is intentionally CGO-free and lib-free for GPUs: platform files
// shell out to the vendor tools that the user already has installed
// (nvidia-smi, rocm-smi, system_profiler) and parse their textual output.
// CPU and RAM detection uses gopsutil/v4 which is pure Go.
//
// Detection is best-effort. If a probe fails (no nvidia-smi on PATH, no
// rocm-smi installed, etc.) the corresponding GPUInfo is simply omitted
// rather than returning an error. A node with no detected GPU lands in the
// Micro tier and the recommender suggests a CPU-only model.
package hardware

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/host"
	"github.com/shirou/gopsutil/v4/mem"
)

// HardwareInfo is the cross-platform summary of a host's compute resources.
type HardwareInfo struct {
	OS         OSInfo    `json:"os" yaml:"os"`
	CPU        CPUInfo   `json:"cpu" yaml:"cpu"`
	RAM        RAMInfo   `json:"ram" yaml:"ram"`
	GPUs       []GPUInfo `json:"gpus" yaml:"gpus"`
	DetectedAt time.Time `json:"detected_at" yaml:"detected_at"`

	// Warnings lists non-fatal issues encountered during detection
	// (e.g. "nvidia-smi present but returned no devices",
	// "PowerShell registry lookup failed; falling back to WMI"). Used by
	// the CLI to surface remediation hints to the user.
	Warnings []string `json:"warnings,omitempty" yaml:"warnings,omitempty"`
}

// OSInfo identifies the host operating system.
type OSInfo struct {
	Family   string `json:"family" yaml:"family"`     // "linux", "darwin", "windows"
	Arch     string `json:"arch" yaml:"arch"`         // "amd64", "arm64"
	Platform string `json:"platform" yaml:"platform"` // distro / release name when available
	Kernel   string `json:"kernel,omitempty" yaml:"kernel,omitempty"`
}

// CPUInfo describes the host CPU.
type CPUInfo struct {
	ModelName string `json:"model_name" yaml:"model_name"`
	Cores     int    `json:"cores" yaml:"cores"`     // physical
	Threads   int    `json:"threads" yaml:"threads"` // logical
}

// RAMInfo describes installed system memory.
type RAMInfo struct {
	TotalBytes uint64 `json:"total_bytes" yaml:"total_bytes"`
}

// GPUInfo describes a single GPU. A host may have zero, one, or many.
//
// VRAMBytes for Apple Silicon GPUs is pre-computed as half of system RAM
// (UMA convention) at detection time, so EffectiveVRAMBytes can simply sum
// without special-casing.
type GPUInfo struct {
	Vendor    string `json:"vendor" yaml:"vendor"`         // "nvidia", "amd", "apple", "intel", "unknown"
	Model     string `json:"model" yaml:"model"`           // human-readable name
	VRAMBytes uint64 `json:"vram_bytes" yaml:"vram_bytes"` // dedicated VRAM, or UMA half-share for Apple Silicon
	Driver    string `json:"driver,omitempty" yaml:"driver,omitempty"`
	UMA       bool   `json:"uma,omitempty" yaml:"uma,omitempty"` // unified memory architecture (Apple Silicon)
}

// EffectiveVRAMBytes returns the total VRAM the host can offer to a model.
// Multi-GPU systems sum across cards; Apple Silicon UMA is already
// represented as a single GPUInfo with VRAMBytes = system_ram / 2.
func (h HardwareInfo) EffectiveVRAMBytes() uint64 {
	var total uint64
	for _, g := range h.GPUs {
		total += g.VRAMBytes
	}
	return total
}

// EffectiveVRAMGB returns EffectiveVRAMBytes converted to GiB, rounded.
func (h HardwareInfo) EffectiveVRAMGB() float64 {
	return float64(h.EffectiveVRAMBytes()) / float64(1<<30)
}

// RAMGB returns total RAM in GiB.
func (h HardwareInfo) RAMGB() float64 {
	return float64(h.RAM.TotalBytes) / float64(1<<30)
}

// PrimaryGPU returns the GPU with the most VRAM, or a zero-value GPUInfo
// if no GPU was detected.
func (h HardwareInfo) PrimaryGPU() GPUInfo {
	var best GPUInfo
	for _, g := range h.GPUs {
		if g.VRAMBytes > best.VRAMBytes {
			best = g
		}
	}
	return best
}

// HasGPU reports whether at least one GPU was detected.
func (h HardwareInfo) HasGPU() bool {
	return len(h.GPUs) > 0
}

// Detect probes the host and returns a populated HardwareInfo. It never
// returns an error: any probe failures are recorded as Warnings on the
// returned struct so the caller can decide whether to surface them.
//
// The context bounds shellout duration (each platform probe respects it);
// pass a context.WithTimeout if you need a hard ceiling on init wall-time.
//
// If platform-specific GPU probes find nothing AND the CPU model name
// implies an integrated GPU (Intel Core, AMD Ryzen mobile/APU, Apple
// Silicon, Snapdragon), a synthetic UMA GPUInfo is added. This safety
// net ensures users land in Edge tier instead of Micro when WMI / rocm-
// smi / system_profiler are sick, denied, or missing.
func Detect(ctx context.Context) HardwareInfo {
	info := HardwareInfo{
		DetectedAt: time.Now().UTC(),
		OS:         detectOS(),
		CPU:        detectCPU(),
		RAM:        detectRAM(),
	}
	gpus, warnings := detectGPUs(ctx, &info)
	info.GPUs = gpus
	info.Warnings = append(info.Warnings, warnings...)

	if !info.HasGPU() {
		if synth, ok := inferIntegratedGPUFromCPU(info.CPU, info.RAM.TotalBytes); ok {
			info.GPUs = []GPUInfo{synth}
			info.Warnings = append(info.Warnings,
				"GPU probe returned nothing; inferred integrated GPU from CPU model and applied UMA half-share")
		}
	}
	return info
}

// detectOS uses gopsutil/host plus runtime constants. Failures degrade to
// Go's runtime values rather than returning an error.
func detectOS() OSInfo {
	out := OSInfo{
		Family: runtime.GOOS,
		Arch:   runtime.GOARCH,
	}
	hi, err := host.Info()
	if err == nil {
		out.Platform = hi.Platform
		if hi.PlatformVersion != "" {
			out.Platform = strings.TrimSpace(hi.Platform + " " + hi.PlatformVersion)
		}
		out.Kernel = hi.KernelVersion
	}
	return out
}

// detectCPU uses gopsutil/cpu. Falls back to runtime.NumCPU() for thread
// count if gopsutil fails.
func detectCPU() CPUInfo {
	out := CPUInfo{
		Threads: runtime.NumCPU(),
	}
	physical, err := cpu.Counts(false)
	if err == nil && physical > 0 {
		out.Cores = physical
	} else {
		out.Cores = out.Threads
	}
	logical, err := cpu.Counts(true)
	if err == nil && logical > 0 {
		out.Threads = logical
	}
	infos, err := cpu.Info()
	if err == nil && len(infos) > 0 {
		out.ModelName = strings.TrimSpace(infos[0].ModelName)
	}
	return out
}

// detectRAM uses gopsutil/mem. Returns zero on failure (caller treats
// zero RAM as detection failure and may print a warning).
func detectRAM() RAMInfo {
	v, err := mem.VirtualMemory()
	if err != nil {
		return RAMInfo{}
	}
	return RAMInfo{TotalBytes: v.Total}
}

// String returns a one-line human summary suitable for CLI output.
func (h HardwareInfo) String() string {
	var gpu string
	if h.HasGPU() {
		p := h.PrimaryGPU()
		gpu = fmt.Sprintf("%s %s (%.0f GB VRAM)", p.Vendor, p.Model, float64(p.VRAMBytes)/float64(1<<30))
		if len(h.GPUs) > 1 {
			gpu = fmt.Sprintf("%s + %d more (%.0f GB total)", gpu, len(h.GPUs)-1, h.EffectiveVRAMGB())
		}
	} else {
		gpu = "no GPU detected (CPU-only)"
	}
	return fmt.Sprintf("%s/%s, %s, %d cores, %.0f GB RAM, GPU: %s",
		h.OS.Family, h.OS.Arch,
		strings.TrimSpace(h.CPU.ModelName),
		h.CPU.Cores,
		h.RAMGB(),
		gpu,
	)
}
