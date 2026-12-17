// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package mesh: tactical / DDIL mode.
//
// tactical SOF operators in the Indo-Pacific work in DDIL conditions
// (Disconnected, Degraded, Intermittent, Limited). Tactical mode disables
// every Mycelium feature that would phone home or emit a signature on the
// local segment, and loads peers from a hand-deployed static manifest
// instead of discovering them.
//
// Tactical mode disables:
//   - mDNS advertisement and listener (EM signature emission risk)
//   - Kademlia DHT bootstrap (no internet dependency)
//   - NAT/STUN discovery (no public IP probing)
//   - Open-add /mesh/peers POST (invite token still required)
//
// Tactical mode requires:
//   - A peer manifest YAML at MeshConfig.PeerManifestPath listing every
//     authorized peer with its cert fingerprint pre-pinned.
//   - Mesh secret + TLS cert/key paths configured.
//
// The peer manifest is loaded at start; modifications during runtime
// require a process restart (intentional: mesh membership changes are an
// admin action, not an ambient phenomenon, in tactical posture).
package mesh

import (
	"fmt"
	"os"
	"time"

	"gopkg.in/yaml.v3"
)

// ============================================================================
// PEER MANIFEST
// ============================================================================

// PeerManifest is the on-disk format for the tactical-mode peer list.
// One file per mesh; hand-distributed by the team admin (typically via
// signed bundle or QR + mnemonic for offline transfer).
type PeerManifest struct {
	// MeshID identifies the mesh this manifest belongs to. Verified
	// against MeshConfig.MeshID at load; mismatch is a hard error.
	MeshID string `yaml:"mesh_id"`

	// IssuedAt records when the manifest was minted. Operators use this
	// to detect stale manifests in the field.
	IssuedAt time.Time `yaml:"issued_at"`

	// Peers is the list of authorized peers + their cert fingerprints.
	Peers []ManifestPeer `yaml:"peers"`
}

// ManifestPeer is a single authorized peer entry.
type ManifestPeer struct {
	NodeID          string `yaml:"node_id"`
	Address         string `yaml:"address"` // e.g. https://10.0.0.10:8443
	CertFingerprint string `yaml:"cert_fingerprint"`
	Model           string `yaml:"model,omitempty"`
	ContextWindow   int    `yaml:"context_window,omitempty"`
	ThroughputTPS   float64 `yaml:"throughput_tps,omitempty"`
	Classification  string `yaml:"classification,omitempty"`
}

// LoadPeerManifest reads + parses the YAML manifest at path.
func LoadPeerManifest(path string) (*PeerManifest, error) {
	if path == "" {
		return nil, fmt.Errorf("mesh/tactical: peer manifest path required")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("mesh/tactical: read manifest %s: %w", path, err)
	}
	var m PeerManifest
	if err := yaml.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("mesh/tactical: parse manifest %s: %w", path, err)
	}
	if m.MeshID == "" {
		return nil, fmt.Errorf("mesh/tactical: manifest %s missing mesh_id", path)
	}
	if len(m.Peers) == 0 {
		return nil, fmt.Errorf("mesh/tactical: manifest %s lists zero peers", path)
	}
	for i, p := range m.Peers {
		if p.NodeID == "" {
			return nil, fmt.Errorf("mesh/tactical: manifest peer #%d missing node_id", i)
		}
		if p.Address == "" {
			return nil, fmt.Errorf("mesh/tactical: manifest peer %s missing address", p.NodeID)
		}
		if p.CertFingerprint == "" {
			return nil, fmt.Errorf("mesh/tactical: manifest peer %s missing cert_fingerprint", p.NodeID)
		}
	}
	return &m, nil
}

// SavePeerManifest writes the manifest to path with restrictive perms.
// Used by operator tooling that mints fresh manifests for distribution.
func SavePeerManifest(path string, m *PeerManifest) error {
	data, err := yaml.Marshal(m)
	if err != nil {
		return fmt.Errorf("mesh/tactical: marshal manifest: %w", err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("mesh/tactical: write manifest %s: %w", path, err)
	}
	return nil
}

// ============================================================================
// APPLY MANIFEST
// ============================================================================

// ApplyManifest registers every peer in the manifest into the mesh
// registry and pins each peer's cert fingerprint into the mesh pin
// store. Returns the count of peers registered. Subsequent calls
// overwrite previous registrations (manifest is the source of truth).
//
// Tactical mode requires this to be called once after mesh start; v1.0
// does not auto-watch the manifest file for changes (intentional: mesh
// membership changes are an admin action, not ambient).
func (m *Mesh) ApplyManifest(manifest *PeerManifest) (int, error) {
	if manifest == nil {
		return 0, fmt.Errorf("mesh/tactical: manifest is nil")
	}
	if m.config.MeshID != "" && manifest.MeshID != m.config.MeshID {
		return 0, fmt.Errorf("mesh/tactical: manifest mesh_id %q does not match local mesh_id %q",
			manifest.MeshID, m.config.MeshID)
	}
	now := time.Now()
	for _, mp := range manifest.Peers {
		peer := &Peer{
			NodeID:         mp.NodeID,
			Address:        mp.Address,
			Model:          mp.Model,
			ContextWindow:  mp.ContextWindow,
			ThroughputTPS:  mp.ThroughputTPS,
			Classification: mp.Classification,
			LastSeen:       now,
			Reputation:     0.85, // pre-vetted via manifest = high trust
		}
		m.registry.Register(peer)
		m.pins.Pin(mp.NodeID, mp.CertFingerprint)
	}
	m.logger.Info("tactical manifest applied",
		"mesh_id", manifest.MeshID,
		"peers", len(manifest.Peers),
		"issued_at", manifest.IssuedAt,
	)
	return len(manifest.Peers), nil
}
