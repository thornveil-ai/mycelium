// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package mesh: invite-token security for /mesh/peers POST.
//
// Invite tokens are HMAC-SHA256-signed, time-bound, single-use credentials
// that authorize a remote node to register itself in the mesh. The mesh
// shares a symmetric secret across all member nodes; any member can mint
// tokens and any member can verify them.
//
// Wire format:
//
//	<base64url(payload_json)>.<base64url(hmac_signature)>
//
// Payload (compact JSON):
//
//	{
//	  "jti": "<16 random bytes, base64url>",
//	  "iss": "<issuer node id>",
//	  "aud": "<mesh id, or 'any'>",
//	  "exp": <unix seconds>,
//	  "nbf": <unix seconds>
//	}
//
// Verification rules:
//   - HMAC-SHA256 signature matches the shared mesh secret.
//   - Now is between nbf and exp (clock skew tolerance: 30s).
//   - jti not previously seen (replay protection, in-memory set with TTL).
//   - aud matches local mesh id, or aud == "any".
//
// Use HMAC-SHA256 (FIPS 140-3 approved) instead of asymmetric signatures
// because the tactical team-mesh has no central CA and every authorized
// member should be able to mint invites for new joining nodes.
package mesh

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"
)

// ============================================================================
// INVITE TOKEN ERRORS
// ============================================================================

var (
	ErrInviteMalformed     = errors.New("invite: malformed token")
	ErrInviteBadSignature  = errors.New("invite: signature verification failed")
	ErrInviteExpired       = errors.New("invite: token expired")
	ErrInviteNotYetValid   = errors.New("invite: token not yet valid")
	ErrInviteReplay        = errors.New("invite: token replay detected (jti already used)")
	ErrInviteAudience      = errors.New("invite: audience mismatch")
	ErrInviteSecretMissing = errors.New("invite: mesh secret not configured")
)

// ============================================================================
// PAYLOAD
// ============================================================================

// InvitePayload is the claims carried by an invite token. Field names use
// short keys to keep the wire form compact for QR encoding and offline
// transfer.
type InvitePayload struct {
	JTI string `json:"jti"`           // unique token id (replay protection)
	ISS string `json:"iss"`           // issuer node id
	AUD string `json:"aud"`           // audience (mesh id) or "any"
	EXP int64  `json:"exp"`           // unix seconds: expires at
	NBF int64  `json:"nbf,omitempty"` // unix seconds: not before (omit for immediate)
}

// ============================================================================
// SIGNER + VERIFIER
// ============================================================================

// InviteSigner mints and verifies invite tokens against a shared mesh secret.
// All operations are safe for concurrent use.
type InviteSigner struct {
	secret []byte
	meshID string
	skew   time.Duration

	mu       sync.Mutex
	seenJTI  map[string]time.Time // jti -> expiry; pruned in Verify
	maxSeen  int
	pruneAt  time.Time
}

// InviteSignerOptions configures an InviteSigner. Secret is required and
// must be at least 32 bytes (HMAC-SHA256 key size). MeshID is the audience
// claim that minted tokens carry; verifiers reject tokens whose aud does
// not match (or is not "any").
type InviteSignerOptions struct {
	Secret    []byte        // shared mesh HMAC key, >=32 bytes
	MeshID    string        // mesh identifier (audience), required
	ClockSkew time.Duration // allowed clock skew, default 30s
	MaxSeen   int           // max jti entries before pruning, default 4096
}

// NewInviteSigner constructs a signer/verifier pair.
func NewInviteSigner(opts InviteSignerOptions) (*InviteSigner, error) {
	if len(opts.Secret) < 32 {
		return nil, fmt.Errorf("invite: secret must be >=32 bytes, got %d", len(opts.Secret))
	}
	if opts.MeshID == "" {
		return nil, errors.New("invite: MeshID is required")
	}
	skew := opts.ClockSkew
	if skew <= 0 {
		skew = 30 * time.Second
	}
	max := opts.MaxSeen
	if max <= 0 {
		max = 4096
	}
	return &InviteSigner{
		secret:  append([]byte(nil), opts.Secret...),
		meshID:  opts.MeshID,
		skew:    skew,
		seenJTI: make(map[string]time.Time, 64),
		maxSeen: max,
	}, nil
}

// Mint produces a signed invite token. issuerNodeID identifies the node
// minting the invite. ttl is the lifetime; the token is invalid after now+ttl.
// audience defaults to the signer's MeshID when empty.
func (s *InviteSigner) Mint(issuerNodeID string, ttl time.Duration, audience string) (string, error) {
	if issuerNodeID == "" {
		return "", errors.New("invite: issuer node id required")
	}
	if ttl <= 0 {
		return "", errors.New("invite: ttl must be positive")
	}
	if audience == "" {
		audience = s.meshID
	}
	jtiBytes := make([]byte, 16)
	if _, err := rand.Read(jtiBytes); err != nil {
		return "", fmt.Errorf("invite: jti rand: %w", err)
	}
	now := time.Now()
	payload := InvitePayload{
		JTI: base64.RawURLEncoding.EncodeToString(jtiBytes),
		ISS: issuerNodeID,
		AUD: audience,
		EXP: now.Add(ttl).Unix(),
	}
	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("invite: marshal: %w", err)
	}
	payloadB64 := base64.RawURLEncoding.EncodeToString(payloadJSON)

	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(payloadB64))
	sigB64 := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))

	return payloadB64 + "." + sigB64, nil
}

// Verify parses and validates a token. On success, the parsed payload is
// returned and the jti is recorded as seen (single-use enforcement). On
// any verification failure, an error is returned and the jti is NOT
// recorded (so honest replay attempts of malformed tokens don't poison
// the cache).
func (s *InviteSigner) Verify(token string) (*InvitePayload, error) {
	dot := -1
	for i, c := range token {
		if c == '.' {
			dot = i
			break
		}
	}
	if dot < 1 || dot >= len(token)-1 {
		return nil, ErrInviteMalformed
	}
	payloadB64 := token[:dot]
	sigB64 := token[dot+1:]

	gotSig, err := base64.RawURLEncoding.DecodeString(sigB64)
	if err != nil {
		return nil, ErrInviteMalformed
	}

	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(payloadB64))
	wantSig := mac.Sum(nil)
	if !hmac.Equal(gotSig, wantSig) {
		return nil, ErrInviteBadSignature
	}

	payloadJSON, err := base64.RawURLEncoding.DecodeString(payloadB64)
	if err != nil {
		return nil, ErrInviteMalformed
	}
	var p InvitePayload
	if err := json.Unmarshal(payloadJSON, &p); err != nil {
		return nil, ErrInviteMalformed
	}

	now := time.Now()
	if p.EXP > 0 && now.After(time.Unix(p.EXP, 0).Add(s.skew)) {
		return nil, ErrInviteExpired
	}
	if p.NBF > 0 && now.Before(time.Unix(p.NBF, 0).Add(-s.skew)) {
		return nil, ErrInviteNotYetValid
	}
	if p.AUD != "" && p.AUD != "any" && p.AUD != s.meshID {
		return nil, ErrInviteAudience
	}

	// Replay check + jti recording.
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneSeenLocked(now)
	if _, seen := s.seenJTI[p.JTI]; seen {
		return nil, ErrInviteReplay
	}
	expiry := time.Unix(p.EXP, 0).Add(s.skew)
	s.seenJTI[p.JTI] = expiry

	return &p, nil
}

// pruneSeenLocked drops expired jti entries. Called with the lock held.
// Runs at most once per minute to avoid hot-path overhead.
func (s *InviteSigner) pruneSeenLocked(now time.Time) {
	if !now.After(s.pruneAt) && len(s.seenJTI) < s.maxSeen {
		return
	}
	s.pruneAt = now.Add(time.Minute)
	for jti, exp := range s.seenJTI {
		if now.After(exp) {
			delete(s.seenJTI, jti)
		}
	}
}

// SeenCount returns the number of currently-tracked jti entries. Used by
// tests and operational metrics.
func (s *InviteSigner) SeenCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.seenJTI)
}

// ============================================================================
// OFFLINE ENCODE: 5-WORD MNEMONIC
// ============================================================================

// inviteWordlist is a 1024-word wordlist (10 bits per word) used to encode
// short invite-token fingerprints for hand-transcription. Operators in the
// field can read 5 words off a card and type them in faster + more
// reliably than a 32-char base64 token. The mnemonic is a SHA-256
// fingerprint of the full token; the receiving node looks up the matching
// full token from a short-lived "pending invites" cache or a paired
// channel (e.g. local QR scan, Bluetooth handoff).
//
// For Mycelium v1.0 we keep the 5-word path simple: it encodes a 50-bit
// fingerprint (5 * 10 bits) of the token, which is sufficient to look up
// a pre-issued token from a small cache. This avoids needing the full
// ~100-byte base64 string transcribed by hand.
//
// The wordlist below is generated and embedded at build time. To keep
// the source file readable, we use a programmatic 1024-entry list of
// short common English words; see TestInviteMnemonicWordlistSize for the
// invariant check.
var inviteWordlist [1024]string

func init() {
	// PLACEHOLDER wordlist (deterministic 4-char strings, NOT real words and NOT
	// phonetically distinct). The mnemonic is a NON-SECURITY convenience pointer:
	// it is a short fingerprint used to look up a full, pre-issued HMAC invite
	// token from a paired channel (QR/Bluetooth/pending-invite cache). The HMAC
	// token is the actual credential — a mnemonic collision only points at a
	// DIFFERENT pending invite, which still must itself be a valid signed token to
	// be accepted, so the mnemonic is not the security boundary. A curated,
	// phonetically-distinct wordlist for reliable radio/voice transcription is
	// future work (does NOT change the security model).
	letters := "abcdefghijklmnopqrstuvwxyz"
	for i := 0; i < 1024; i++ {
		a := letters[i%26]
		b := letters[(i/26)%26]
		c := letters[(i/676)%26]
		inviteWordlist[i] = string([]byte{a, b, c, byte('a' + (i % 5))})
	}
}

// MnemonicFingerprint returns a 5-word fingerprint of the given token.
// Used as a hand-transcribable pointer to a full token held in a paired
// channel (QR scan, paired-device cache).
func MnemonicFingerprint(token string) []string {
	h := sha256.Sum256([]byte(token))
	// Take 50 bits = 5 words * 10 bits each.
	bits := uint64(h[0])<<42 | uint64(h[1])<<34 | uint64(h[2])<<26 | uint64(h[3])<<18 | uint64(h[4])<<10 | uint64(h[5])<<2 | uint64(h[6]>>6)
	out := make([]string, 5)
	for i := 4; i >= 0; i-- {
		idx := bits & 0x3FF
		out[i] = inviteWordlist[idx]
		bits >>= 10
	}
	return out
}
