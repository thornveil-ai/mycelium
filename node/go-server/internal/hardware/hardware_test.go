// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package hardware

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jeranaias/mycelium/internal/architect"
)

func TestEffectiveVRAMBytes_Empty(t *testing.T) {
	h := HardwareInfo{}
	if got := h.EffectiveVRAMBytes(); got != 0 {
		t.Fatalf("expected 0 VRAM for empty info, got %d", got)
	}
}

func TestEffectiveVRAMBytes_Single(t *testing.T) {
	h := HardwareInfo{GPUs: []GPUInfo{{VRAMBytes: 24 * (1 << 30)}}}
	want := uint64(24) * (1 << 30)
	if got := h.EffectiveVRAMBytes(); got != want {
		t.Fatalf("expected %d, got %d", want, got)
	}
}

func TestEffectiveVRAMBytes_DualGPU(t *testing.T) {
	h := HardwareInfo{GPUs: []GPUInfo{
		{VRAMBytes: 24 * (1 << 30)},
		{VRAMBytes: 24 * (1 << 30)},
	}}
	want := uint64(48) * (1 << 30)
	if got := h.EffectiveVRAMBytes(); got != want {
		t.Fatalf("dual-GPU sum: expected %d, got %d", want, got)
	}
}

func TestPrimaryGPU_PicksLargest(t *testing.T) {
	h := HardwareInfo{GPUs: []GPUInfo{
		{Model: "small", VRAMBytes: 8 * (1 << 30)},
		{Model: "big", VRAMBytes: 24 * (1 << 30)},
		{Model: "medium", VRAMBytes: 16 * (1 << 30)},
	}}
	if h.PrimaryGPU().Model != "big" {
		t.Fatalf("expected biggest GPU, got %q", h.PrimaryGPU().Model)
	}
}

func TestHasGPU(t *testing.T) {
	if (HardwareInfo{}).HasGPU() {
		t.Fatal("empty info should not report GPU present")
	}
	h := HardwareInfo{GPUs: []GPUInfo{{Model: "x"}}}
	if !h.HasGPU() {
		t.Fatal("info with one GPU should report present")
	}
}

// TestAssignTier exercises the full VRAM band table including the
// boundary conditions that have caused real bugs in prior versions
// (off-by-one at the threshold, sub-Edge counts as Micro).
func TestAssignTier(t *testing.T) {
	cases := []struct {
		name    string
		vramGB  uint64
		want    architect.HardwareTier
	}{
		{"no GPU", 0, architect.TierMicro},
		{"2 GB integrated", 2, architect.TierMicro},
		{"4 GB exact", 4, architect.TierEdge},
		{"8 GB laptop", 8, architect.TierEdge},
		{"12 GB exact", 12, architect.TierStandard},
		{"16 GB RX 9070 XT", 16, architect.TierStandard},
		{"23 GB just-under", 23, architect.TierStandard},
		{"24 GB exact", 24, architect.TierPower},
		{"24 GB RTX 4090", 24, architect.TierPower},
		{"48 GB dual 4090", 48, architect.TierPower},
		{"79 GB just-under", 79, architect.TierPower},
		{"80 GB exact", 80, architect.TierFortress},
		{"96 GB RTX 6000", 96, architect.TierFortress},
		{"144 GB H200", 144, architect.TierFortress},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			info := HardwareInfo{}
			if tc.vramGB > 0 {
				info.GPUs = []GPUInfo{{VRAMBytes: tc.vramGB * (1 << 30)}}
			}
			if got := AssignTier(info); got != tc.want {
				t.Fatalf("AssignTier(%dGB) = %s, want %s", tc.vramGB, got, tc.want)
			}
		})
	}
}

func TestTierDescription_Coverage(t *testing.T) {
	tiers := []architect.HardwareTier{
		architect.TierMicro, architect.TierEdge, architect.TierStandard,
		architect.TierPower, architect.TierFortress,
	}
	for _, tier := range tiers {
		desc := TierDescription(tier)
		if desc == "" || desc == "Unknown tier" {
			t.Fatalf("tier %s: missing description", tier)
		}
	}
	if TierDescription("nonsense") != "Unknown tier" {
		t.Fatal("unknown tier should return 'Unknown tier'")
	}
}

func TestRecommendModel_AllTiers(t *testing.T) {
	tiers := []architect.HardwareTier{
		architect.TierMicro, architect.TierEdge, architect.TierStandard,
		architect.TierPower, architect.TierFortress,
	}
	for _, tier := range tiers {
		t.Run(string(tier), func(t *testing.T) {
			r := RecommendModel(tier, HardwareInfo{})
			if r.Model == "" {
				t.Errorf("tier %s: empty Model", tier)
			}
			if r.DisplayName == "" {
				t.Errorf("tier %s: empty DisplayName", tier)
			}
			if r.Quantization == "" {
				t.Errorf("tier %s: empty Quantization", tier)
			}
			if r.ContextWindow <= 0 {
				t.Errorf("tier %s: ContextWindow %d", tier, r.ContextWindow)
			}
		})
	}
}

func TestRecommendModel_AMDStandardUsesOffloadTrick(t *testing.T) {
	info := HardwareInfo{GPUs: []GPUInfo{{
		Vendor:    "amd",
		Model:     "AMD Radeon RX 9070 XT",
		VRAMBytes: 16 * (1 << 30),
	}}}
	r := RecommendModel(architect.TierStandard, info)
	if !strings.Contains(r.LlamaServerArgs, `-ot "ffn_.*_exps\.weight=CPU"`) {
		t.Fatalf("AMD Standard tier should use expert-offload trick; got args: %s", r.LlamaServerArgs)
	}
	if !strings.Contains(strings.ToLower(r.Notes), "offload") {
		t.Fatalf("AMD recommendation should mention offload in notes; got: %s", r.Notes)
	}
}

func TestRecommendModel_NVIDIAFortressUsesVLLM(t *testing.T) {
	info := HardwareInfo{GPUs: []GPUInfo{{
		Vendor:    "nvidia",
		Model:     "NVIDIA RTX 6000 Ada Generation",
		VRAMBytes: 96 * (1 << 30),
	}}}
	r := RecommendModel(architect.TierFortress, info)
	if r.VLLMArgs == "" {
		t.Fatal("Fortress tier should include vLLM args")
	}
	if !strings.Contains(strings.ToLower(r.Model), "maverick") {
		t.Fatalf("Fortress should recommend Maverick; got %s", r.Model)
	}
}

func TestRecommendModel_AppleSiliconEdge(t *testing.T) {
	info := HardwareInfo{
		RAM: RAMInfo{TotalBytes: 16 * (1 << 30)},
		GPUs: []GPUInfo{{
			Vendor:    "apple",
			Model:     "Apple M2",
			VRAMBytes: 8 * (1 << 30), // half of 16 GB system RAM
			UMA:       true,
		}},
	}
	r := RecommendModel(architect.TierEdge, info)
	if !strings.Contains(strings.ToLower(r.Notes), "metal") &&
		!strings.Contains(strings.ToLower(r.Notes), "uma") &&
		!strings.Contains(strings.ToLower(r.Notes), "apple") {
		t.Fatalf("Apple Silicon edge note should mention Metal/UMA/Apple; got: %s", r.Notes)
	}
}

func TestFormatRecommendation_HasAllSections(t *testing.T) {
	r := ModelRecommendation{
		Model:           "x/y",
		DisplayName:     "Display",
		Quantization:    "Q4",
		SizeGB:          1.5,
		ContextWindow:   4096,
		LlamaServerArgs: "--n-gpu-layers 99",
		VLLMArgs:        "--quantization fp8",
		DownloadURL:     "https://example",
		Notes:           "test note",
	}
	out := FormatRecommendation(r)
	for _, want := range []string{
		"Display", "x/y", "Q4", "1.5", "4096",
		"--n-gpu-layers 99", "--quantization fp8", "https://example", "test note",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("FormatRecommendation missing %q\n%s", want, out)
		}
	}
}

// (parseDarwinVRAM lives behind a darwin build tag; it is exercised
// indirectly when this test suite runs on macOS.)

// TestParseRocmSMIJSON exercises the multi-version-tolerant parser.
func TestParseRocmSMIJSON(t *testing.T) {
	cases := []struct {
		name        string
		raw         string
		wantNum     int
		wantVendor  string
		wantVRAM    uint64
		wantNameSub string
	}{
		{
			name: "rocm-smi 5.x style",
			raw: `{
				"card0": {
					"Card series": "AMD Radeon RX 9070 XT",
					"Card model": "0x1234",
					"Card vendor": "Advanced Micro Devices, Inc.",
					"VRAM Total Memory (B)": "17163091968"
				}
			}`,
			wantNum:     1,
			wantVendor:  "amd",
			wantVRAM:    17163091968,
			wantNameSub: "9070",
		},
		{
			name: "two cards",
			raw: `{
				"card0": {"Card series": "AMD Radeon RX 7900 XTX", "VRAM Total Memory (B)": "25769803776"},
				"card1": {"Card series": "AMD Radeon RX 7900 XTX", "VRAM Total Memory (B)": "25769803776"}
			}`,
			wantNum:    2,
			wantVendor: "amd",
			wantVRAM:   25769803776,
		},
		{
			name: "skip non-card keys",
			raw: `{
				"system": {"Driver version": "1.2.3"},
				"card0": {"Card series": "AMD MI300X", "VRAM Total Memory (B)": "206158430208"}
			}`,
			wantNum:    1,
			wantVendor: "amd",
			wantVRAM:   206158430208,
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseRocmSMIJSON([]byte(tc.raw))
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(got) != tc.wantNum {
				t.Fatalf("got %d GPUs, want %d", len(got), tc.wantNum)
			}
			if tc.wantNum == 0 {
				return
			}
			g := got[0]
			if g.Vendor != tc.wantVendor {
				t.Errorf("vendor %q, want %q", g.Vendor, tc.wantVendor)
			}
			if g.VRAMBytes != tc.wantVRAM {
				t.Errorf("VRAMBytes %d, want %d", g.VRAMBytes, tc.wantVRAM)
			}
			if tc.wantNameSub != "" && !strings.Contains(g.Model, tc.wantNameSub) {
				t.Errorf("model %q does not contain %q", g.Model, tc.wantNameSub)
			}
		})
	}
}

// TestDetect_RealHost actually runs detection on the host running the
// test. We cannot assert specific hardware (the test runs everywhere)
// but we CAN assert detection completes without error and returns
// sensible OS/CPU/RAM values.
func TestDetect_RealHost(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	info := Detect(ctx)
	if info.OS.Family == "" {
		t.Fatal("OS family must be populated")
	}
	if info.OS.Arch == "" {
		t.Fatal("OS arch must be populated")
	}
	if info.CPU.Threads <= 0 {
		t.Fatalf("CPU threads must be positive, got %d", info.CPU.Threads)
	}
	if info.RAM.TotalBytes == 0 {
		t.Fatal("RAM detection should not return 0 on a normal host")
	}
	if info.DetectedAt.IsZero() {
		t.Fatal("DetectedAt must be set")
	}
	// Sanity-check the human summary.
	s := info.String()
	if !strings.Contains(s, info.OS.Family) {
		t.Errorf("String() missing OS family: %s", s)
	}
}

func TestDetect_RespectsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // already cancelled
	// Should not hang or panic; CPU/RAM still come back since they don't
	// depend on shellouts. GPU probes will short-circuit via cancelled ctx.
	info := Detect(ctx)
	if info.OS.Family == "" {
		t.Fatal("Detect with cancelled ctx still must populate OS")
	}
}
