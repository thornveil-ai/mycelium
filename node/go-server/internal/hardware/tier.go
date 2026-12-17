// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package hardware

import (
	"github.com/jeranaias/mycelium/internal/architect"
)

// VRAM-band thresholds for tier assignment, in bytes. A host whose
// effective VRAM is at least the threshold qualifies for that tier; the
// highest matching tier wins.
//
// These thresholds are derived from the locked plan
// (effervescent-splashing-umbrella.md) and align with the typical bands
// for consumer + prosumer + datacenter hardware as of 2026:
//
//	Fortress  >= 80 GB   (H100, A100 80GB, RTX 6000 Ada 96GB, Blackwell Max-Q)
//	Power     24 - 80 GB (RTX 4090, 3090 Ti, RX 7900 XTX, dual consumer)
//	Standard  12 - 24 GB (RTX 4080, 3080, RX 7900 XT, RX 9070 XT)
//	Edge       4 - 12 GB (RTX 4060, M-series Mac UMA shares, older consumer)
//	Micro    < 4 GB / no GPU (mobile, integrated, low-end laptops)
const (
	tierFortressMinBytes uint64 = 80 * (1 << 30)
	tierPowerMinBytes    uint64 = 24 * (1 << 30)
	tierStandardMinBytes uint64 = 12 * (1 << 30)
	tierEdgeMinBytes     uint64 = 4 * (1 << 30)
)

// AssignTier maps a HardwareInfo to an architect.HardwareTier using the
// host's effective VRAM. CPU/RAM are NOT factored into tier assignment by
// design: tier represents "what model class can this node serve," and
// modern LLM inference is VRAM-bound, not RAM-bound or CPU-bound.
//
// A host with no detected GPU lands in TierMicro. The recommender will
// suggest a small CPU-only model (Llama-3.2-1B Q4 or similar).
func AssignTier(info HardwareInfo) architect.HardwareTier {
	vram := info.EffectiveVRAMBytes()
	switch {
	case vram >= tierFortressMinBytes:
		return architect.TierFortress
	case vram >= tierPowerMinBytes:
		return architect.TierPower
	case vram >= tierStandardMinBytes:
		return architect.TierStandard
	case vram >= tierEdgeMinBytes:
		return architect.TierEdge
	default:
		return architect.TierMicro
	}
}

// TierDescription returns a one-line human description of a tier, used in
// CLI output and node-config.yaml comments.
func TierDescription(t architect.HardwareTier) string {
	switch t {
	case architect.TierFortress:
		return "Fortress (>=80 GB VRAM): datacenter / workstation class"
	case architect.TierPower:
		return "Power (24-80 GB VRAM): high-end consumer / prosumer"
	case architect.TierStandard:
		return "Standard (12-24 GB VRAM): mainstream gaming / creator"
	case architect.TierEdge:
		return "Edge (4-12 GB VRAM): entry-level discrete or Apple Silicon"
	case architect.TierMicro:
		return "Micro (<4 GB VRAM): mobile / integrated / CPU-only"
	default:
		return "Unknown tier"
	}
}
