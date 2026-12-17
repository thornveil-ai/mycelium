// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package mesh

import (
	"crypto/rand"
	"errors"
	"strings"
	"testing"
	"time"
)

func mustSecret(t *testing.T) []byte {
	t.Helper()
	s := make([]byte, 32)
	if _, err := rand.Read(s); err != nil {
		t.Fatalf("rand: %v", err)
	}
	return s
}

func mustSigner(t *testing.T) *InviteSigner {
	t.Helper()
	s, err := NewInviteSigner(InviteSignerOptions{
		Secret: mustSecret(t),
		MeshID: "test-mesh",
	})
	if err != nil {
		t.Fatalf("NewInviteSigner: %v", err)
	}
	return s
}

func TestInvite_RoundTrip(t *testing.T) {
	s := mustSigner(t)
	tok, err := s.Mint("issuer-node", time.Hour, "")
	if err != nil {
		t.Fatalf("mint: %v", err)
	}
	if !strings.Contains(tok, ".") {
		t.Fatalf("token missing separator: %q", tok)
	}
	p, err := s.Verify(tok)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if p.ISS != "issuer-node" {
		t.Errorf("iss=%q want issuer-node", p.ISS)
	}
	if p.AUD != "test-mesh" {
		t.Errorf("aud=%q want test-mesh", p.AUD)
	}
	if p.JTI == "" {
		t.Error("jti is empty")
	}
}

func TestInvite_RejectsEmptySecret(t *testing.T) {
	_, err := NewInviteSigner(InviteSignerOptions{
		Secret: []byte("too-short"),
		MeshID: "m",
	})
	if err == nil {
		t.Fatal("expected error for short secret")
	}
}

func TestInvite_RejectsEmptyMeshID(t *testing.T) {
	_, err := NewInviteSigner(InviteSignerOptions{
		Secret: mustSecret(t),
		MeshID: "",
	})
	if err == nil {
		t.Fatal("expected error for empty mesh id")
	}
}

func TestInvite_DetectsTamperedPayload(t *testing.T) {
	s := mustSigner(t)
	tok, _ := s.Mint("iss", time.Hour, "")
	parts := strings.SplitN(tok, ".", 2)
	if len(parts) != 2 || len(parts[0]) == 0 {
		t.Fatalf("bad token format")
	}
	// Flip the last byte of the payload to a guaranteed-different char.
	last := parts[0][len(parts[0])-1]
	replacement := byte('X')
	if last == 'X' {
		replacement = 'Y'
	}
	tampered := parts[0][:len(parts[0])-1] + string(replacement) + "." + parts[1]
	_, err := s.Verify(tampered)
	if !errors.Is(err, ErrInviteBadSignature) && !errors.Is(err, ErrInviteMalformed) {
		t.Errorf("expected sig/malformed error, got %v", err)
	}
}

func TestInvite_DetectsTamperedSignature(t *testing.T) {
	s := mustSigner(t)
	tok, _ := s.Mint("iss", time.Hour, "")
	parts := strings.SplitN(tok, ".", 2)
	if len(parts) != 2 || len(parts[1]) == 0 {
		t.Fatalf("malformed token: %q", tok)
	}
	// Pick a replacement char that is guaranteed different from the
	// original last char and is itself a valid base64url alphabet char.
	last := parts[1][len(parts[1])-1]
	replacement := byte('A')
	if last == 'A' {
		replacement = 'B'
	}
	tampered := parts[0] + "." + parts[1][:len(parts[1])-1] + string(replacement)
	_, err := s.Verify(tampered)
	if !errors.Is(err, ErrInviteBadSignature) && !errors.Is(err, ErrInviteMalformed) {
		t.Errorf("expected sig/malformed error, got %v", err)
	}
}

func TestInvite_RejectsMalformedToken(t *testing.T) {
	s := mustSigner(t)
	cases := []string{"", "no-dot", ".", "x.", ".y", "not.base64!@#"}
	for _, c := range cases {
		_, err := s.Verify(c)
		if err == nil {
			t.Errorf("verify(%q) returned nil error", c)
		}
	}
}

func TestInvite_DetectsExpiry(t *testing.T) {
	s := mustSigner(t)
	tok, err := s.Mint("iss", 1*time.Millisecond, "")
	if err != nil {
		t.Fatalf("mint: %v", err)
	}
	// Sleep beyond clock skew tolerance (default 30s in production; we
	// override skew via custom signer for this test to keep it fast).
	fast, err := NewInviteSigner(InviteSignerOptions{
		Secret:    s.secret,
		MeshID:    s.meshID,
		ClockSkew: 1 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	time.Sleep(20 * time.Millisecond)
	_, err = fast.Verify(tok)
	if !errors.Is(err, ErrInviteExpired) {
		t.Errorf("expected expired, got %v", err)
	}
}

func TestInvite_DetectsReplay(t *testing.T) {
	s := mustSigner(t)
	tok, _ := s.Mint("iss", time.Hour, "")
	if _, err := s.Verify(tok); err != nil {
		t.Fatalf("first verify: %v", err)
	}
	_, err := s.Verify(tok)
	if !errors.Is(err, ErrInviteReplay) {
		t.Errorf("expected replay, got %v", err)
	}
}

func TestInvite_AudienceMismatch(t *testing.T) {
	mintSecret := mustSecret(t)
	signer1, _ := NewInviteSigner(InviteSignerOptions{Secret: mintSecret, MeshID: "mesh-a"})
	signer2, _ := NewInviteSigner(InviteSignerOptions{Secret: mintSecret, MeshID: "mesh-b"})
	tok, _ := signer1.Mint("iss", time.Hour, "mesh-a")
	_, err := signer2.Verify(tok)
	if !errors.Is(err, ErrInviteAudience) {
		t.Errorf("expected audience mismatch, got %v", err)
	}
}

func TestInvite_AnyAudience(t *testing.T) {
	mintSecret := mustSecret(t)
	signer1, _ := NewInviteSigner(InviteSignerOptions{Secret: mintSecret, MeshID: "mesh-a"})
	signer2, _ := NewInviteSigner(InviteSignerOptions{Secret: mintSecret, MeshID: "mesh-b"})
	tok, _ := signer1.Mint("iss", time.Hour, "any")
	if _, err := signer2.Verify(tok); err != nil {
		t.Errorf("any audience should be accepted, got %v", err)
	}
}

func TestInvite_DifferentSecretRejects(t *testing.T) {
	s1, _ := NewInviteSigner(InviteSignerOptions{Secret: mustSecret(t), MeshID: "m"})
	s2, _ := NewInviteSigner(InviteSignerOptions{Secret: mustSecret(t), MeshID: "m"})
	tok, _ := s1.Mint("iss", time.Hour, "")
	_, err := s2.Verify(tok)
	if !errors.Is(err, ErrInviteBadSignature) {
		t.Errorf("expected sig error with different secret, got %v", err)
	}
}

func TestInvite_SeenCountIncrements(t *testing.T) {
	s := mustSigner(t)
	for i := 0; i < 5; i++ {
		tok, _ := s.Mint("iss", time.Hour, "")
		if _, err := s.Verify(tok); err != nil {
			t.Fatalf("verify %d: %v", i, err)
		}
	}
	if got := s.SeenCount(); got != 5 {
		t.Errorf("seen=%d want 5", got)
	}
}

func TestInvite_MnemonicFingerprintDeterministic(t *testing.T) {
	tok := "alpha.bravo"
	a := MnemonicFingerprint(tok)
	b := MnemonicFingerprint(tok)
	if len(a) != 5 || len(b) != 5 {
		t.Fatalf("expected 5-word output, got %d / %d", len(a), len(b))
	}
	for i := range a {
		if a[i] != b[i] {
			t.Errorf("fingerprint not deterministic at %d: %q vs %q", i, a[i], b[i])
		}
	}
}

func TestInvite_MnemonicFingerprintDistinguishes(t *testing.T) {
	a := MnemonicFingerprint("token-one")
	b := MnemonicFingerprint("token-two")
	if strings.Join(a, " ") == strings.Join(b, " ") {
		t.Error("fingerprints of distinct tokens collided")
	}
}

func TestInvite_WordlistSizeInvariant(t *testing.T) {
	if len(inviteWordlist) != 1024 {
		t.Fatalf("wordlist size = %d, want 1024", len(inviteWordlist))
	}
	// Also verify no empty entries.
	for i, w := range inviteWordlist {
		if w == "" {
			t.Errorf("wordlist[%d] is empty", i)
		}
	}
}
