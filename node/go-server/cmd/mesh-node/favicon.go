// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package main

import (
	"bytes"
	"encoding/binary"
	"image/color"
	"net/http"
	"sync"
)

// faviconBytes is the lazily-generated 16x16 ICO served at /favicon.ico.
// Same circle render as the tray icon, in Mycelium accent green. Cached
// after first generation.
var (
	faviconOnce sync.Once
	faviconBuf  []byte
)

// buildFaviconHandler returns the GET /favicon.ico handler.
func buildFaviconHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		faviconOnce.Do(func() {
			faviconBuf = generateFaviconICO(color.RGBA{R: 0x3f, G: 0xb9, B: 0x50, A: 0xff})
		})
		w.Header().Set("Content-Type", "image/x-icon")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		_, _ = w.Write(faviconBuf)
	}
}

// generateFaviconICO writes a 16x16 32bpp ICO containing a filled circle
// in the given color. Same encoder shape as cmd/mycelium-tray/icon.go;
// inlined here to avoid the cmd-to-cmd import.
func generateFaviconICO(c color.RGBA) []byte {
	const (
		w        = 16
		h        = 16
		bpp      = 32
		dibSize  = 40
		xorBytes = w * h * 4
		andBytes = (w * h) / 8
	)
	imageBytes := uint32(dibSize + xorBytes + andBytes)

	buf := new(bytes.Buffer)
	binary.Write(buf, binary.LittleEndian, uint16(0))
	binary.Write(buf, binary.LittleEndian, uint16(1))
	binary.Write(buf, binary.LittleEndian, uint16(1))
	buf.WriteByte(byte(w))
	buf.WriteByte(byte(h))
	buf.WriteByte(0)
	buf.WriteByte(0)
	binary.Write(buf, binary.LittleEndian, uint16(1))
	binary.Write(buf, binary.LittleEndian, uint16(bpp))
	binary.Write(buf, binary.LittleEndian, imageBytes)
	binary.Write(buf, binary.LittleEndian, uint32(22))

	binary.Write(buf, binary.LittleEndian, uint32(dibSize))
	binary.Write(buf, binary.LittleEndian, int32(w))
	binary.Write(buf, binary.LittleEndian, int32(h*2))
	binary.Write(buf, binary.LittleEndian, uint16(1))
	binary.Write(buf, binary.LittleEndian, uint16(bpp))
	for i := 0; i < 6; i++ {
		binary.Write(buf, binary.LittleEndian, uint32(0))
	}

	const cx, cy, radius = 8.0, 8.0, 7.0
	r2 := radius * radius
	for y := h - 1; y >= 0; y-- {
		for x := 0; x < w; x++ {
			dx := float64(x) - cx + 0.5
			dy := float64(y) - cy + 0.5
			if dx*dx+dy*dy <= r2 {
				buf.WriteByte(c.B)
				buf.WriteByte(c.G)
				buf.WriteByte(c.R)
				buf.WriteByte(c.A)
			} else {
				buf.WriteByte(0)
				buf.WriteByte(0)
				buf.WriteByte(0)
				buf.WriteByte(0)
			}
		}
	}
	buf.Write(make([]byte, andBytes))
	return buf.Bytes()
}
