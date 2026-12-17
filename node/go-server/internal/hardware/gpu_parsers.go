// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package hardware

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// parseRocmSMIJSON parses the JSON output of `rocm-smi --showproductname
// --showmeminfo vram --json`. The shape is a top-level object keyed by
// card identifier (e.g. "card0", "card1"); each value is a flat map of
// stringly-typed fields. Field names vary slightly across rocm-smi
// versions, so we accept several spellings.
//
// Example (rocm-smi 5.x+):
//
//	{
//	  "card0": {
//	    "Card series": "AMD Radeon RX 9070 XT",
//	    "Card model": "0x1234",
//	    "Card vendor": "Advanced Micro Devices, Inc.",
//	    "Card SKU": "...",
//	    "VRAM Total Memory (B)": "17163091968"
//	  }
//	}
//
// Returns an empty slice (not nil) if no recognizable cards were present.
func parseRocmSMIJSON(raw []byte) ([]GPUInfo, error) {
	var top map[string]map[string]string
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, fmt.Errorf("rocm-smi json: %w", err)
	}
	gpus := make([]GPUInfo, 0, len(top))
	for cardID, fields := range top {
		// Skip non-card top-level keys (rocm-smi may emit "system" or "warnings").
		if !strings.HasPrefix(strings.ToLower(cardID), "card") {
			continue
		}
		name := firstNonEmpty(fields,
			"Card series", "Card model", "Card SKU", "GPU model")
		if name == "" {
			name = "AMD GPU " + cardID
		}
		vramRaw := firstNonEmpty(fields,
			"VRAM Total Memory (B)", "VRAM Total (B)", "VRAM Total Memory")
		var vram uint64
		if vramRaw != "" {
			vram, _ = strconv.ParseUint(strings.TrimSpace(vramRaw), 10, 64)
		}
		gpus = append(gpus, GPUInfo{
			Vendor:    "amd",
			Model:     name,
			VRAMBytes: vram,
		})
	}
	return gpus, nil
}

// firstNonEmpty returns the first non-empty value from m looked up by the
// supplied keys, in order.
func firstNonEmpty(m map[string]string, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
