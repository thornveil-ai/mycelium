// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package mesh

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTactical_LoadPeerManifest(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "peers.yaml")
	manifest := `
mesh_id: alpha-team
issued_at: 2026-05-06T10:00:00Z
peers:
  - node_id: team-server
    address: https://10.0.0.10:8443
    cert_fingerprint: abc123def456
    model: gemma-4-26b
    context_window: 32768
    classification: UNCLASS
  - node_id: toughbook-tom
    address: https://10.0.0.20:8443
    cert_fingerprint: 7890abcdef12
    model: gemma-4-12b
    context_window: 16384
    classification: UNCLASS
`
	if err := os.WriteFile(path, []byte(manifest), 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	m, err := LoadPeerManifest(path)
	if err != nil {
		t.Fatalf("LoadPeerManifest: %v", err)
	}
	if m.MeshID != "alpha-team" {
		t.Errorf("mesh_id=%q", m.MeshID)
	}
	if len(m.Peers) != 2 {
		t.Errorf("peers=%d want 2", len(m.Peers))
	}
	if m.Peers[0].NodeID != "team-server" {
		t.Errorf("peer 0 node_id=%q", m.Peers[0].NodeID)
	}
	if m.Peers[1].CertFingerprint != "7890abcdef12" {
		t.Errorf("peer 1 fingerprint=%q", m.Peers[1].CertFingerprint)
	}
}

func TestTactical_RejectsManifestWithoutMeshID(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "peers.yaml")
	bad := `
peers:
  - node_id: x
    address: https://1.1.1.1:1
    cert_fingerprint: a
`
	_ = os.WriteFile(path, []byte(bad), 0o600)
	_, err := LoadPeerManifest(path)
	if err == nil {
		t.Fatal("expected error for missing mesh_id")
	}
	if !strings.Contains(err.Error(), "mesh_id") {
		t.Errorf("expected mesh_id error, got: %v", err)
	}
}

func TestTactical_RejectsManifestWithEmptyPeers(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "peers.yaml")
	bad := `
mesh_id: alpha
peers: []
`
	_ = os.WriteFile(path, []byte(bad), 0o600)
	_, err := LoadPeerManifest(path)
	if err == nil {
		t.Fatal("expected error for empty peers")
	}
	if !strings.Contains(err.Error(), "zero peers") {
		t.Errorf("expected zero-peers error, got: %v", err)
	}
}

func TestTactical_RejectsPeerMissingFields(t *testing.T) {
	cases := map[string]string{
		"missing node_id":         "mesh_id: m\npeers:\n  - address: https://1.1.1.1:1\n    cert_fingerprint: a\n",
		"missing address":         "mesh_id: m\npeers:\n  - node_id: x\n    cert_fingerprint: a\n",
		"missing cert_fingerprint": "mesh_id: m\npeers:\n  - node_id: x\n    address: https://1.1.1.1:1\n",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "peers.yaml")
			_ = os.WriteFile(path, []byte(body), 0o600)
			_, err := LoadPeerManifest(path)
			if err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestTactical_RoundTripSaveLoad(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "peers.yaml")
	original := &PeerManifest{
		MeshID:   "round-trip",
		IssuedAt: time.Date(2026, 5, 6, 10, 0, 0, 0, time.UTC),
		Peers: []ManifestPeer{
			{
				NodeID:          "n1",
				Address:         "https://10.0.0.1:8443",
				CertFingerprint: "fp1",
				Model:           "m",
				ContextWindow:   1024,
				Classification:  "UNCLASS",
			},
		},
	}
	if err := SavePeerManifest(path, original); err != nil {
		t.Fatalf("save: %v", err)
	}
	loaded, err := LoadPeerManifest(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if loaded.MeshID != original.MeshID {
		t.Errorf("mesh_id round-trip failed: %q vs %q", loaded.MeshID, original.MeshID)
	}
	if len(loaded.Peers) != 1 || loaded.Peers[0].NodeID != "n1" {
		t.Errorf("peer round-trip failed")
	}
}

func TestTactical_ApplyManifestPinsAndRegisters(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := DefaultConfig("host-node")
	cfg.MeshID = "alpha"
	cfg.Tactical = true
	m, err := New(ctx, cfg, logger)
	if err != nil {
		t.Fatalf("mesh.New: %v", err)
	}
	defer m.Stop()

	manifest := &PeerManifest{
		MeshID: "alpha",
		Peers: []ManifestPeer{
			{NodeID: "p1", Address: "https://10.0.0.1:8443", CertFingerprint: "fp1", Classification: "UNCLASS"},
			{NodeID: "p2", Address: "https://10.0.0.2:8443", CertFingerprint: "fp2", Classification: "UNCLASS"},
		},
	}
	n, err := m.ApplyManifest(manifest)
	if err != nil {
		t.Fatalf("ApplyManifest: %v", err)
	}
	if n != 2 {
		t.Errorf("registered=%d want 2", n)
	}
	if m.Registry().Count() != 2 {
		t.Errorf("registry count=%d want 2", m.Registry().Count())
	}
	if m.Pins().Get("p1") != "fp1" {
		t.Errorf("p1 pin=%q want fp1", m.Pins().Get("p1"))
	}
	if m.Pins().Get("p2") != "fp2" {
		t.Errorf("p2 pin=%q want fp2", m.Pins().Get("p2"))
	}
}

func TestTactical_ApplyManifestRejectsMeshIDMismatch(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := DefaultConfig("host-node")
	cfg.MeshID = "alpha"
	m, err := New(ctx, cfg, logger)
	if err != nil {
		t.Fatalf("mesh.New: %v", err)
	}
	defer m.Stop()

	manifest := &PeerManifest{
		MeshID: "DIFFERENT-MESH",
		Peers: []ManifestPeer{
			{NodeID: "p1", Address: "https://10.0.0.1:8443", CertFingerprint: "fp1"},
		},
	}
	_, err = m.ApplyManifest(manifest)
	if err == nil {
		t.Fatal("expected mesh_id mismatch error")
	}
	if !strings.Contains(err.Error(), "mesh_id") {
		t.Errorf("expected mesh_id mismatch, got: %v", err)
	}
	if m.Registry().Count() != 0 {
		t.Errorf("registry should be empty after rejected manifest, got %d", m.Registry().Count())
	}
}

func TestTactical_ApplyManifestNilRejected(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := DefaultConfig("host-node")
	m, err := New(ctx, cfg, logger)
	if err != nil {
		t.Fatalf("mesh.New: %v", err)
	}
	defer m.Stop()

	_, err = m.ApplyManifest(nil)
	if err == nil {
		t.Fatal("expected error for nil manifest")
	}
}

func TestTactical_DisableMDNSAndNATNoCrash(t *testing.T) {
	// Booting a mesh with DisableMDNS + DisableNAT (or Tactical=true)
	// must succeed, must not call Discovery.Start, must not call NAT.Discover,
	// and Stop must be safe.
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := DefaultConfig("tac-node")
	cfg.Tactical = true
	m, err := New(ctx, cfg, logger)
	if err != nil {
		t.Fatalf("mesh.New tactical: %v", err)
	}
	// Stop must not deadlock or panic even though Discovery.Start was
	// never called.
	m.Stop()
}

func TestTactical_LoadManifestFileNotFound(t *testing.T) {
	_, err := LoadPeerManifest("/this/path/should/not/exist/peers.yaml")
	if err == nil {
		t.Fatal("expected error for missing file")
	}
}

func TestTactical_LoadManifestEmptyPath(t *testing.T) {
	_, err := LoadPeerManifest("")
	if err == nil {
		t.Fatal("expected error for empty path")
	}
}
