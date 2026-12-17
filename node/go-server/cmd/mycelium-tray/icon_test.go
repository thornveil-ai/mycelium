// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package main

import (
	"encoding/binary"
	"testing"
)

func TestGenerateICO_Header(t *testing.T) {
	data := generateICO(colorGreen)
	if len(data) != 1118 {
		t.Fatalf("expected ICO size 1118 bytes, got %d", len(data))
	}
	// ICONDIR magic.
	if binary.LittleEndian.Uint16(data[0:2]) != 0 {
		t.Error("ICONDIR.reserved should be 0")
	}
	if binary.LittleEndian.Uint16(data[2:4]) != 1 {
		t.Error("ICONDIR.type should be 1 (icon)")
	}
	if binary.LittleEndian.Uint16(data[4:6]) != 1 {
		t.Error("ICONDIR.count should be 1")
	}
	// First entry: 16x16, 32bpp.
	if data[6] != 16 || data[7] != 16 {
		t.Errorf("first entry dimensions wrong: %dx%d", data[6], data[7])
	}
	if binary.LittleEndian.Uint16(data[12:14]) != 32 {
		t.Errorf("first entry bitCount should be 32, got %d", binary.LittleEndian.Uint16(data[12:14]))
	}
	// Pixel offset should be 22.
	if binary.LittleEndian.Uint32(data[18:22]) != 22 {
		t.Errorf("first entry imageOffset should be 22, got %d", binary.LittleEndian.Uint32(data[18:22]))
	}
}

func TestIconForStatus_NeverEmpty(t *testing.T) {
	for _, s := range []string{"healthy", "degraded", "isolated", "starting", "error", "unknown", ""} {
		if len(iconForStatus(s)) == 0 {
			t.Errorf("iconForStatus(%q) returned empty bytes", s)
		}
	}
}
