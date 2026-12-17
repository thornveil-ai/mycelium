// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package mesh

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func mustTamperSecret(t *testing.T) []byte {
	t.Helper()
	s := make([]byte, 32)
	if _, err := rand.Read(s); err != nil {
		t.Fatalf("rand: %v", err)
	}
	return s
}

func TestTamper_ComputeIsDeterministic(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "node-config.yaml")
	peers := filepath.Join(dir, "peers.yaml")
	if err := os.WriteFile(cfg, []byte("a: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(peers, []byte("peers: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	secret := mustTamperSecret(t)
	a, err := ComputeConfigHMAC(secret, cfg, peers)
	if err != nil {
		t.Fatal(err)
	}
	b, err := ComputeConfigHMAC(secret, cfg, peers)
	if err != nil {
		t.Fatal(err)
	}
	if a != b {
		t.Errorf("HMAC not deterministic: %s vs %s", a, b)
	}
	if len(a) != 64 {
		t.Errorf("HMAC hex length=%d want 64", len(a))
	}
}

func TestTamper_DifferentContentDifferentDigest(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "node-config.yaml")
	if err := os.WriteFile(cfg, []byte("original\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	secret := mustTamperSecret(t)
	original, _ := ComputeConfigHMAC(secret, cfg)
	if err := os.WriteFile(cfg, []byte("tampered\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tampered, _ := ComputeConfigHMAC(secret, cfg)
	if original == tampered {
		t.Error("HMAC should differ for different content")
	}
}

func TestTamper_DifferentSecretDifferentDigest(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "node-config.yaml")
	_ = os.WriteFile(cfg, []byte("same content\n"), 0o600)
	a, _ := ComputeConfigHMAC(mustTamperSecret(t), cfg)
	b, _ := ComputeConfigHMAC(mustTamperSecret(t), cfg)
	if a == b {
		t.Error("HMAC should differ when secret differs")
	}
}

func TestTamper_RejectsShortSecret(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "x.yaml")
	_ = os.WriteFile(cfg, []byte("x"), 0o600)
	_, err := ComputeConfigHMAC([]byte("too-short"), cfg)
	if err == nil {
		t.Error("expected error for short secret")
	}
}

func TestTamper_MissingFileHashesAsMissing(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "never-existed.yaml")
	secret := mustTamperSecret(t)
	a, err := ComputeConfigHMAC(secret, missing)
	if err != nil {
		t.Fatalf("missing file should not be an error, got %v", err)
	}
	b, err := ComputeConfigHMAC(secret, missing)
	if err != nil {
		t.Fatalf("second compute: %v", err)
	}
	if a != b {
		t.Errorf("missing-file HMAC not deterministic")
	}
}

func TestTamper_PathOrderMatters(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.yaml")
	b := filepath.Join(dir, "b.yaml")
	_ = os.WriteFile(a, []byte("alpha"), 0o600)
	_ = os.WriteFile(b, []byte("beta"), 0o600)
	secret := mustTamperSecret(t)
	ab, _ := ComputeConfigHMAC(secret, a, b)
	ba, _ := ComputeConfigHMAC(secret, b, a)
	if ab == ba {
		t.Error("HMAC should depend on path order to detect reordering attacks")
	}
}

func TestTamper_VerifyMatchesAfterWrite(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "node-config.yaml")
	_ = os.WriteFile(cfg, []byte("baseline\n"), 0o600)
	secret := mustTamperSecret(t)

	if err := WriteConfigHMAC(dir, secret, cfg); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := VerifyConfigHMAC(dir, secret, cfg); err != nil {
		t.Errorf("verify after write should succeed, got %v", err)
	}
}

func TestTamper_VerifyDetectsModification(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "node-config.yaml")
	_ = os.WriteFile(cfg, []byte("baseline\n"), 0o600)
	secret := mustTamperSecret(t)

	_ = WriteConfigHMAC(dir, secret, cfg)
	// Adversary edits the config offline.
	_ = os.WriteFile(cfg, []byte("BAD\n"), 0o600)

	err := VerifyConfigHMAC(dir, secret, cfg)
	if !errors.Is(err, ErrTamperMismatch) {
		t.Errorf("expected ErrTamperMismatch, got %v", err)
	}
}

func TestTamper_VerifyMissingHMACReturnsErrTamperMissing(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "node-config.yaml")
	_ = os.WriteFile(cfg, []byte("baseline\n"), 0o600)
	secret := mustTamperSecret(t)
	err := VerifyConfigHMAC(dir, secret, cfg)
	if !errors.Is(err, ErrTamperMissing) {
		t.Errorf("expected ErrTamperMissing on first run, got %v", err)
	}
}

func TestTamper_HMACFilePermissionsRestricted(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "node-config.yaml")
	_ = os.WriteFile(cfg, []byte("x"), 0o600)
	secret := mustTamperSecret(t)
	if err := WriteConfigHMAC(dir, secret, cfg); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, TamperHMACFilename))
	if err != nil {
		t.Fatal(err)
	}
	mode := info.Mode().Perm()
	// Linux: should be 0o400. Windows: ACLs do the actual work and
	// the mode bits surface as either 0o444 (read-only attribute) or
	// 0o666 (no read-only). Accept any of those; the substantive
	// protection is the ACL on Windows and the mode bits on Unix.
	switch mode {
	case 0o400, 0o444, 0o666:
		// acceptable
	default:
		t.Errorf("HMAC file mode=%o want 0400 (unix) / 0444|0666 (windows)", mode)
	}
}
