// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

//go:build !linux && !darwin && !windows

package hardware

import "context"

// detectGPUs on unsupported platforms returns no GPUs and a single
// warning so the user knows detection was a no-op rather than confirming
// "you have no GPU."
func detectGPUs(_ context.Context, _ *HardwareInfo) ([]GPUInfo, []string) {
	return nil, []string{"GPU detection not implemented for this OS; treat as CPU-only"}
}
