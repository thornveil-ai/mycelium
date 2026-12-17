// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package mesh

import (
	"bytes"
	"context"
	"crypto/rand"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestZeroize_RemovesFiles(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.pem")
	b := filepath.Join(dir, "b.key")
	if err := os.WriteFile(a, []byte("secret-a"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b, []byte("secret-b"), 0o600); err != nil {
		t.Fatal(err)
	}
	res := Zeroize(ZeroizeOptions{
		Paths:  []string{a, b},
		Logger: silentLogger(),
	})
	if len(res.Removed) != 2 {
		t.Errorf("removed=%d want 2; failed=%v", len(res.Removed), res.Failed)
	}
	if len(res.Failed) != 0 {
		t.Errorf("failed=%v", res.Failed)
	}
	if _, err := os.Stat(a); !os.IsNotExist(err) {
		t.Errorf("file a still exists after zeroize")
	}
	if _, err := os.Stat(b); !os.IsNotExist(err) {
		t.Errorf("file b still exists after zeroize")
	}
}

func TestZeroize_OverwritesBeforeRemove(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "secret.pem")
	original := bytes.Repeat([]byte("AB"), 1024) // 2 KiB of "AB" pattern
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}

	// Verify overwrite ran by checking that a peek before delete would
	// have seen non-original bytes. We can't read the file after delete,
	// so we instead test the overwriteFile helper directly.
	if err := overwriteFile(path, int64(len(original))); err != nil {
		t.Fatalf("overwriteFile: %v", err)
	}
	post, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read post-overwrite: %v", err)
	}
	if bytes.Equal(post, original) {
		t.Error("post-overwrite content equals original; overwrite did not happen")
	}
	if len(post) != len(original) {
		t.Errorf("post-overwrite length=%d want %d", len(post), len(original))
	}
}

func TestZeroize_MissingFilesNotErrors(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "never-existed.pem")
	res := Zeroize(ZeroizeOptions{
		Paths:  []string{missing},
		Logger: silentLogger(),
	})
	if len(res.Failed) != 0 {
		t.Errorf("missing file should not be failure: %v", res.Failed)
	}
	if len(res.Missing) != 1 {
		t.Errorf("missing=%d want 1", len(res.Missing))
	}
}

func TestZeroize_RefusesDirectory(t *testing.T) {
	dir := t.TempDir()
	res := Zeroize(ZeroizeOptions{
		Paths:  []string{dir},
		Logger: silentLogger(),
	})
	if len(res.Failed) != 1 {
		t.Errorf("expected 1 failure for directory, got %v", res.Failed)
	}
}

func TestZeroize_Idempotent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "x.pem")
	_ = os.WriteFile(path, []byte("data"), 0o600)
	for i := 0; i < 3; i++ {
		res := Zeroize(ZeroizeOptions{Paths: []string{path}, Logger: silentLogger()})
		// First call: removed=1. Subsequent: missing=1, failed=0.
		if len(res.Failed) != 0 {
			t.Errorf("iter %d: unexpected failures: %v", i, res.Failed)
		}
	}
}

func TestZeroize_EmptyPathsNoOp(t *testing.T) {
	res := Zeroize(ZeroizeOptions{Paths: nil, Logger: silentLogger()})
	if len(res.Removed)+len(res.Failed)+len(res.Missing) != 0 {
		t.Errorf("empty paths should be no-op, got %+v", res)
	}
}

func TestZeroize_SkipOverwriteStillRemoves(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "x.pem")
	_ = os.WriteFile(path, []byte("data"), 0o600)
	res := Zeroize(ZeroizeOptions{
		Paths:         []string{path},
		Logger:        silentLogger(),
		SkipOverwrite: true,
	})
	if len(res.Removed) != 1 {
		t.Errorf("removed=%d want 1", len(res.Removed))
	}
	if len(res.Overwrote) != 0 {
		t.Errorf("overwrote=%d want 0 (skipped)", len(res.Overwrote))
	}
}

func TestZeroize_InviteSecretWipedInPlace(t *testing.T) {
	secret := make([]byte, 32)
	_, _ = rand.Read(secret)
	original := make([]byte, len(secret))
	copy(original, secret)

	signer, err := NewInviteSigner(InviteSignerOptions{
		Secret: secret,
		MeshID: "m",
	})
	if err != nil {
		t.Fatalf("NewInviteSigner: %v", err)
	}

	// Mint a valid token before zeroize.
	tok, err := signer.Mint("iss", time.Hour, "")
	if err != nil {
		t.Fatalf("mint: %v", err)
	}

	signer.ZeroizeSecret()

	// Internal secret slice should be nil now (re-zeroizing safe).
	if signer.secret != nil {
		t.Error("expected internal secret slice to be nil after zeroize")
	}

	// Re-zeroize must be safe.
	signer.ZeroizeSecret()

	// Verify after zeroize MUST fail (no secret to validate against).
	// Since the underlying bytes are gone, the HMAC computation produces
	// garbage and the signature won't match.
	_, err = signer.Verify(tok)
	if err == nil {
		t.Error("verify after zeroize should fail")
	}
}

func TestZeroize_PinStoreClearedAll(t *testing.T) {
	store := NewPinStore()
	store.Pin("a", "fp-a")
	store.Pin("b", "fp-b")
	store.Pin("c", "fp-c")
	if store.Count() != 3 {
		t.Fatalf("setup: count=%d want 3", store.Count())
	}
	store.ZeroizeAll()
	if store.Count() != 0 {
		t.Errorf("after zeroize, count=%d want 0", store.Count())
	}
	if got := store.Get("a"); got != "" {
		t.Errorf("expected empty pin after zeroize, got %q", got)
	}
}

func TestZeroize_MeshLevelWipesEverything(t *testing.T) {
	dir := t.TempDir()
	tlsCert := filepath.Join(dir, "cert.pem")
	tlsKey := filepath.Join(dir, "key.pem")
	manifest := filepath.Join(dir, "peers.yaml")
	_ = os.WriteFile(tlsCert, []byte("CERT"), 0o600)
	_ = os.WriteFile(tlsKey, []byte("KEY"), 0o600)
	_ = os.WriteFile(manifest, []byte("MANIFEST"), 0o600)

	logger := silentLogger()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := DefaultConfig("zero-node")
	cfg.MeshID = "alpha"
	cfg.InviteSecret = make([]byte, 32)
	_, _ = rand.Read(cfg.InviteSecret)
	m, err := New(ctx, cfg, logger)
	if err != nil {
		t.Fatalf("mesh.New: %v", err)
	}
	defer m.Stop()

	// Pin some peers + register them so we can confirm post-zeroize
	// they are gone.
	m.Pins().Pin("p1", "fp1")
	m.Registry().Register(&Peer{
		NodeID: "p1", Address: "127.0.0.1:1", Classification: "UNCLASS",
		LastSeen: time.Now(),
	})

	res := m.Zeroize(ZeroizeOptions{
		Paths:  []string{tlsCert, tlsKey, manifest},
		Logger: silentLogger(),
	})
	if len(res.Removed) != 3 {
		t.Errorf("removed=%d want 3 (failed=%v)", len(res.Removed), res.Failed)
	}
	if m.Pins().Count() != 0 {
		t.Errorf("pins not zeroized; count=%d", m.Pins().Count())
	}
	if m.Registry().Count() != 0 {
		t.Errorf("registry not zeroized; count=%d", m.Registry().Count())
	}
	if m.invites != nil && m.invites.secret != nil {
		t.Error("invite secret not zeroized in mesh")
	}
}

func TestZeroize_VolatileKeysGeneratesInMemoryOnly(t *testing.T) {
	logger := silentLogger()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := DefaultConfig("vol-node")
	cfg.VolatileKeys = true
	// Intentionally set TLS paths; volatile mode must IGNORE them.
	cfg.TLSCertPath = filepath.Join(t.TempDir(), "should-not-exist.pem")
	cfg.TLSKeyPath = filepath.Join(t.TempDir(), "should-not-exist.key")

	m, err := New(ctx, cfg, logger)
	if err != nil {
		t.Fatalf("mesh.New volatile: %v", err)
	}
	defer m.Stop()

	if m.TLSCert() == nil {
		t.Fatal("expected TLS cert to be present (volatile in-memory)")
	}
	if _, err := os.Stat(cfg.TLSCertPath); !os.IsNotExist(err) {
		t.Errorf("TLSCertPath should not exist on disk in volatile mode, got err=%v", err)
	}
	if _, err := os.Stat(cfg.TLSKeyPath); !os.IsNotExist(err) {
		t.Errorf("TLSKeyPath should not exist on disk in volatile mode, got err=%v", err)
	}
}

func TestZeroize_VolatileKeysFreshCertEachStart(t *testing.T) {
	// Two New() calls in volatile mode should produce DIFFERENT cert
	// fingerprints (no shared persistence).
	logger := silentLogger()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := DefaultConfig("vol-node")
	cfg.VolatileKeys = true

	m1, err := New(ctx, cfg, logger)
	if err != nil {
		t.Fatalf("mesh.New 1: %v", err)
	}
	fp1, _ := CertFingerprintFromTLS(m1.TLSCert())
	m1.Stop()

	m2, err := New(ctx, cfg, logger)
	if err != nil {
		t.Fatalf("mesh.New 2: %v", err)
	}
	defer m2.Stop()
	fp2, _ := CertFingerprintFromTLS(m2.TLSCert())

	if fp1 == fp2 {
		t.Error("expected different cert fingerprints across volatile starts")
	}
}

func TestZeroize_TacticalStopWipesSecret(t *testing.T) {
	logger := silentLogger()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := DefaultConfig("tac-node")
	cfg.Tactical = true
	cfg.MeshID = "tac"
	cfg.InviteSecret = make([]byte, 32)
	_, _ = rand.Read(cfg.InviteSecret)

	m, err := New(ctx, cfg, logger)
	if err != nil {
		t.Fatalf("mesh.New: %v", err)
	}
	signer := m.invites
	if signer == nil {
		t.Fatal("invites signer expected")
	}
	if signer.secret == nil {
		t.Fatal("setup: secret should be non-nil")
	}

	m.Stop()

	if signer.secret != nil {
		t.Error("tactical Stop should have wiped invite secret")
	}
}

func TestZeroize_EnsureSecretFromMemoryWipesDisk(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mesh-secret")
	want := []byte("super-secret-32-bytes-padded----")
	if err := os.WriteFile(path, want, 0o600); err != nil {
		t.Fatal(err)
	}
	got, wiped, err := EnsureSecretFromMemory(path, true)
	if err != nil {
		t.Fatalf("EnsureSecretFromMemory: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("returned secret does not match")
	}
	if !wiped {
		t.Error("expected wiped=true in volatile mode")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("secret file still on disk after volatile read")
	}
}

func TestZeroize_EnsureSecretFromMemoryNonVolatile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mesh-secret")
	if err := os.WriteFile(path, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, wiped, err := EnsureSecretFromMemory(path, false)
	if err != nil {
		t.Fatalf("EnsureSecretFromMemory: %v", err)
	}
	if wiped {
		t.Error("non-volatile read should not wipe")
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("secret file should still exist; got err=%v", err)
	}
}

func TestZeroize_CommonZeroizePathsReturnsExpectedSet(t *testing.T) {
	got := CommonZeroizePaths("/cfg")
	want := []string{
		"node-config.yaml", "cert.pem", "key.pem", "mesh-secret",
		"peers.yaml", "audit.log", "audit.log.hmac", "pins.json",
	}
	if len(got) != len(want) {
		t.Errorf("got %d paths want %d", len(got), len(want))
	}
	// Verify each expected base name appears in the returned list.
	for _, w := range want {
		found := false
		for _, g := range got {
			if filepath.Base(g) == w {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("expected base name %q not found in %v", w, got)
		}
	}
}

func TestZeroize_CommonZeroizePathsEmptyConfigDir(t *testing.T) {
	if got := CommonZeroizePaths(""); got != nil {
		t.Errorf("empty configDir should return nil, got %v", got)
	}
}

func silentLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}
