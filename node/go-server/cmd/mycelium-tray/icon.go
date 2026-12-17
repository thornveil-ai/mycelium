// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package main

import (
	"bytes"
	"encoding/binary"
	"image/color"
)

// generateICO returns a 16x16 32bpp ICO file containing a filled circle
// in the given color on a transparent background. Used to color-code the
// system-tray icon by mesh status (green=healthy, yellow=degraded,
// red=unreachable, gray=isolated).
//
// ICO format reference: a single-image ICO is laid out as:
//
//   6  bytes ICONDIR:        reserved=0, type=1, count=1
//   16 bytes ICONDIRENTRY:   16x16, 32bpp, byteCount, offset=22
//   40 bytes BITMAPINFOHEADER: width=16, height=32 (h*2 per ICO spec)
//   1024 bytes XOR mask:     16x16 BGRA pixels (bottom-up)
//   32   bytes AND mask:     16x16 1-bpp transparency (bottom-up)
//
// Total: 6 + 16 + 40 + 1024 + 32 = 1118 bytes.
func generateICO(c color.RGBA) []byte {
	const (
		w        = 16
		h        = 16
		bpp      = 32
		dibSize  = 40
		xorBytes = w * h * 4 // 1024
		andBytes = (w * h) / 8 // 32
	)
	imageBytes := uint32(dibSize + xorBytes + andBytes)

	buf := new(bytes.Buffer)

	// ICONDIR.
	binary.Write(buf, binary.LittleEndian, uint16(0)) // reserved
	binary.Write(buf, binary.LittleEndian, uint16(1)) // type=icon
	binary.Write(buf, binary.LittleEndian, uint16(1)) // count

	// ICONDIRENTRY.
	buf.WriteByte(byte(w))
	buf.WriteByte(byte(h))
	buf.WriteByte(0) // colorCount = 0 (not palette)
	buf.WriteByte(0) // reserved
	binary.Write(buf, binary.LittleEndian, uint16(1))   // planes
	binary.Write(buf, binary.LittleEndian, uint16(bpp)) // bitCount
	binary.Write(buf, binary.LittleEndian, imageBytes)  // bytes in res
	binary.Write(buf, binary.LittleEndian, uint32(22))  // image offset

	// BITMAPINFOHEADER (height doubled per ICO spec).
	binary.Write(buf, binary.LittleEndian, uint32(dibSize))
	binary.Write(buf, binary.LittleEndian, int32(w))
	binary.Write(buf, binary.LittleEndian, int32(h*2))
	binary.Write(buf, binary.LittleEndian, uint16(1))
	binary.Write(buf, binary.LittleEndian, uint16(bpp))
	binary.Write(buf, binary.LittleEndian, uint32(0)) // compression
	binary.Write(buf, binary.LittleEndian, uint32(0)) // imageSize
	binary.Write(buf, binary.LittleEndian, uint32(0)) // xPels
	binary.Write(buf, binary.LittleEndian, uint32(0)) // yPels
	binary.Write(buf, binary.LittleEndian, uint32(0)) // colorsUsed
	binary.Write(buf, binary.LittleEndian, uint32(0)) // colorsImportant

	// XOR pixel data: 16x16 BGRA, bottom-up. Filled circle radius 7,
	// center (8,8). Alpha = 0 outside the circle (transparent),
	// alpha = c.A inside.
	const cx, cy, radius = 8.0, 8.0, 7.0
	r2 := radius * radius
	for y := h - 1; y >= 0; y-- { // bottom-up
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
				buf.WriteByte(0) // transparent
			}
		}
	}

	// AND mask: 1-bit-per-pixel, padded to 32-bit row width. For a
	// 32bpp icon the alpha channel does the work, so the AND mask is
	// all zero (opaque per-pixel decision delegated to alpha).
	buf.Write(make([]byte, andBytes))

	return buf.Bytes()
}

// Status colors for the tray icon. Colors picked to be visible on both
// light and dark Windows tray backgrounds.
var (
	colorGreen  = color.RGBA{R: 0x3f, G: 0xb9, B: 0x50, A: 0xff} // healthy
	colorYellow = color.RGBA{R: 0xd2, G: 0x99, B: 0x22, A: 0xff} // degraded
	colorGray   = color.RGBA{R: 0x8b, G: 0x94, B: 0x9e, A: 0xff} // isolated
	colorRed    = color.RGBA{R: 0xf8, G: 0x51, B: 0x49, A: 0xff} // error / unreachable
)

// iconForStatus returns the ICO bytes for a given mesh status string.
func iconForStatus(status string) []byte {
	switch status {
	case "healthy":
		return generateICO(colorGreen)
	case "degraded":
		return generateICO(colorYellow)
	case "isolated", "starting":
		return generateICO(colorGray)
	default:
		return generateICO(colorRed)
	}
}
