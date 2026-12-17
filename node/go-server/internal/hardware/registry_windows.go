// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

//go:build windows

package hardware

import (
	"fmt"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// gpuClassGUID is the Windows display-adapter device class. Subkeys
// under it are 4-digit indices (0000, 0001, ...), one per detected
// adapter. Each subkey carries DriverDesc (string) and
// HardwareInformation.qwMemorySize (uint64 VRAM in bytes).
const gpuClassGUID = `SYSTEM\CurrentControlSet\Control\Class\{4d36e968-e325-11ce-bfc1-08002be10318}`

// probeRegistryGoNative reads display-adapter info directly from the
// Windows registry without spawning PowerShell or touching WMI. This
// avoids the failure modes that bit us in detector_windows.go's
// PowerShell path:
//
//   - Get-CimInstance hangs on some Windows 11 builds when WMI is sick.
//   - Get-WmiObject inherits the same WMI dependency.
//   - Get-ChildItem on the GPU class key returns "Requested registry
//     access is not allowed" when the parent key has restrictive ACLs.
//
// The Go registry API opens specific subkey paths by name (0000, 0001,
// ...), which sidesteps the parent-enumeration ACL issue. If the parent
// itself is unreadable, we degrade gracefully and let the PowerShell
// path or CPU-inference fallback take over.
func probeRegistryGoNative() ([]GPUInfo, string) {
	parent, err := registry.OpenKey(registry.LOCAL_MACHINE, gpuClassGUID, registry.READ|registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return nil, fmt.Sprintf("registry open %s: %v", gpuClassGUID, err)
	}
	defer parent.Close()

	subKeys, err := parent.ReadSubKeyNames(-1)
	if err != nil {
		// Fallback: brute-force the conventional 0000-0009 indices. This
		// works even when the parent ACL forbids enumeration, because
		// each subkey may have its own ACL that permits direct open.
		subKeys = make([]string, 10)
		for i := 0; i < 10; i++ {
			subKeys[i] = fmt.Sprintf("%04d", i)
		}
	}

	var gpus []GPUInfo
	for _, name := range subKeys {
		path := gpuClassGUID + `\` + name
		k, err := registry.OpenKey(registry.LOCAL_MACHINE, path, registry.READ)
		if err != nil {
			continue
		}
		desc, _, _ := k.GetStringValue("DriverDesc")
		desc = strings.TrimSpace(desc)
		var driver string
		if dv, _, err := k.GetStringValue("DriverVersion"); err == nil {
			driver = strings.TrimSpace(dv)
		}
		// HardwareInformation.qwMemorySize is QWORD (uint64) on modern
		// drivers. Older drivers store BIN_ARRAY in HardwareInformation
		// .MemorySize; we read both and prefer the qword.
		var vram uint64
		if v, _, err := k.GetIntegerValue("HardwareInformation.qwMemorySize"); err == nil {
			vram = v
		} else if bin, _, err := k.GetBinaryValue("HardwareInformation.MemorySize"); err == nil && len(bin) >= 4 {
			vram = uint64(bin[0]) | uint64(bin[1])<<8 | uint64(bin[2])<<16 | uint64(bin[3])<<24
		}
		k.Close()

		if desc == "" {
			continue
		}
		// Skip non-physical adapters.
		lower := strings.ToLower(desc)
		if strings.Contains(lower, "basic display") ||
			strings.Contains(lower, "remote display") ||
			strings.Contains(lower, "idd hdr") {
			continue
		}
		gpus = append(gpus, GPUInfo{
			Vendor:    inferVendor(desc),
			Model:     desc,
			VRAMBytes: vram,
			Driver:    driver,
		})
	}
	if len(gpus) == 0 {
		return nil, "registry probe found no display adapters"
	}
	return gpus, ""
}
