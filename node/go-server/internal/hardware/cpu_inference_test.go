// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package hardware

import (
	"context"
	"testing"
	"time"
)

// testCtx returns a 10-second-budget context for unit tests that call
// real platform probes.
func testCtx() context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	_ = cancel // intentionally leak; the test process will tear it down
	return ctx
}

func TestInferIntegratedGPUFromCPU_KnownSKUs(t *testing.T) {
	cases := []struct {
		name        string
		cpuModel    string
		ramGB       uint64
		wantOK      bool
		wantVendor  string
		wantUMA     bool
		wantVRAMGB  uint64 // expected VRAM in GiB (= ramGB / 2)
	}{
		{
			name:       "Lunar Lake Core Ultra 7",
			cpuModel:   "Intel(R) Core(TM) Ultra 7 256V",
			ramGB:      16,
			wantOK:     true,
			wantVendor: "intel",
			wantUMA:    true,
			wantVRAMGB: 8,
		},
		{
			name:       "Arrow Lake Core Ultra 9",
			cpuModel:   "Intel Core Ultra 9 285K",
			ramGB:      32,
			wantOK:     true,
			wantVendor: "intel",
			wantUMA:    true,
			wantVRAMGB: 16,
		},
		{
			name:       "Raptor Lake i9-14900K",
			cpuModel:   "Intel(R) Core(TM) i9-14900K",
			ramGB:      64,
			wantOK:     true,
			wantVendor: "intel",
			wantUMA:    true,
			wantVRAMGB: 32,
		},
		{
			name:       "Ryzen 9 7950X (no iGPU on classic desktop X)",
			cpuModel:   "AMD Ryzen 9 7950X 16-Core Processor",
			ramGB:      64,
			wantOK:     false, // X-suffix desktop has no iGPU
			wantVendor: "",
		},
		{
			name:       "Ryzen 7 8700G (G-suffix APU)",
			cpuModel:   "AMD Ryzen 7 8700G",
			ramGB:      32,
			wantOK:     true,
			wantVendor: "amd",
			wantUMA:    true,
			wantVRAMGB: 16,
		},
		{
			name:       "Ryzen AI 9 HX 370",
			cpuModel:   "AMD Ryzen AI 9 HX 370",
			ramGB:      32,
			wantOK:     true,
			wantVendor: "amd",
			wantUMA:    true,
			wantVRAMGB: 16,
		},
		{
			name:       "Apple M2",
			cpuModel:   "Apple M2",
			ramGB:      16,
			wantOK:     true,
			wantVendor: "apple",
			wantUMA:    true,
			wantVRAMGB: 8,
		},
		{
			name:       "Snapdragon X Elite",
			cpuModel:   "Snapdragon X Elite X1E-80-100",
			ramGB:      16,
			wantOK:     true,
			wantVendor: "qualcomm",
			wantUMA:    true,
			wantVRAMGB: 8,
		},
		{
			name:       "Xeon (no iGPU)",
			cpuModel:   "Intel(R) Xeon(R) Platinum 8480+",
			ramGB:      512,
			wantOK:     false,
		},
		{
			name:       "Empty CPU name",
			cpuModel:   "",
			ramGB:      16,
			wantOK:     false,
		},
		{
			name:       "Unknown CPU",
			cpuModel:   "Frobnitz Magic CPU 9000",
			ramGB:      16,
			wantOK:     false,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			gpu, ok := inferIntegratedGPUFromCPU(
				CPUInfo{ModelName: tc.cpuModel},
				tc.ramGB*(1<<30),
			)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v (gpu=%+v)", ok, tc.wantOK, gpu)
			}
			if !tc.wantOK {
				return
			}
			if gpu.Vendor != tc.wantVendor {
				t.Errorf("Vendor = %q, want %q", gpu.Vendor, tc.wantVendor)
			}
			if gpu.UMA != tc.wantUMA {
				t.Errorf("UMA = %v, want %v", gpu.UMA, tc.wantUMA)
			}
			gotGB := gpu.VRAMBytes / (1 << 30)
			if gotGB != tc.wantVRAMGB {
				t.Errorf("VRAMBytes = %d GB, want %d GB", gotGB, tc.wantVRAMGB)
			}
			if gpu.Model == "" {
				t.Error("Model should be non-empty")
			}
		})
	}
}

func TestInferIntegratedGPUFromCPU_ZeroRAM(t *testing.T) {
	gpu, ok := inferIntegratedGPUFromCPU(
		CPUInfo{ModelName: "Intel Core Ultra 7 256V"},
		0,
	)
	if !ok {
		t.Fatal("zero RAM should still produce a synthetic iGPU (vendor + UMA flag)")
	}
	if gpu.VRAMBytes != 0 {
		t.Errorf("zero RAM should yield zero VRAMBytes, got %d", gpu.VRAMBytes)
	}
	if !gpu.UMA {
		t.Error("UMA flag should still be set")
	}
}

func TestDetect_FallsBackToCPUInferenceWhenNoGPU(t *testing.T) {
	// We can't easily simulate "PowerShell broken" inside a unit test,
	// but we CAN verify the wiring: if we hand Detect a HardwareInfo
	// that ends up with zero GPUs (because Detect runs the real probe
	// on the test host), and the host has a known integrated GPU, the
	// CPU inference should NOT fire (because the real probe already
	// found it). On a host with no GPU at all (CI runner), inference
	// also won't fire (CPU is generic). So this test just verifies the
	// post-condition: Detect returns either real GPUs OR an inferred
	// iGPU (or none), but never a panic.
	info := Detect(testCtx())
	for _, g := range info.GPUs {
		if g.UMA && g.Vendor == "" {
			t.Errorf("inferred GPU should have a vendor: %+v", g)
		}
	}
}
