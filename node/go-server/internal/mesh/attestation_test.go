package mesh

import (
	"crypto/ed25519"
	"encoding/base64"
	"testing"
	"time"
)

// FIX 1 — forged version-vector echo is detected as a forgery, and
// VerifiedConverged refuses to report converged while it is present.
func TestAttestation_DetectsForgedConvergence(t *testing.T) {
	self := NewCRDTStore("self")
	self.Put("o1", "v1") // self counter = 1

	// Honest peer: same vv, same value → no forgery, converged.
	honest := []CRDTObject{{ID: "o1", Value: "v1", Version: VersionVector{"self": 1}}}
	if f := self.DetectForgeries(honest); len(f) != 0 {
		t.Fatalf("honest replica must not be flagged, got %v", f)
	}
	if ok, _ := self.VerifiedConverged(honest); !ok {
		t.Fatal("honest matching replica must be verified-converged")
	}

	// Forger: same vv, DIFFERENT payload → forgery, NOT converged.
	forged := []CRDTObject{{ID: "o1", Value: "ATTACKER", Version: VersionVector{"self": 1}}}
	f := self.DetectForgeries(forged)
	if len(f) != 1 || f[0] != "o1" {
		t.Fatalf("forged echo must be detected, got %v", f)
	}
	if ok, bad := self.VerifiedConverged(forged); ok || len(bad) != 1 {
		t.Fatalf("forged echo must NOT be verified-converged (bad=%v)", bad)
	}
}

// FIX 2 — a valid attestation verifies and records; a forged/unknown one does not.
func TestAttestation_HolderSignatureVerification(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	kr := NewTrustKeyring()
	kr.Add("holder", pub, "domain-A")

	att := SignHolderAttestation(priv, "holder", "intel-7", "hashXYZ", "nonce-1")
	if err := VerifyHolderAttestation(kr, att, "hashXYZ"); err != nil {
		t.Fatalf("valid attestation must verify: %v", err)
	}
	// Wrong expected hash → reject.
	if err := VerifyHolderAttestation(kr, att, "different"); err == nil {
		t.Fatal("content-hash mismatch must be rejected")
	}
	// Unknown signer → reject.
	if err := VerifyHolderAttestation(kr, HolderAttestation{NodeID: "stranger"}, ""); err == nil {
		t.Fatal("unknown signer must be rejected")
	}
	// Tampered field → reject (signature no longer matches the canonical message).
	bad := att
	bad.ObjectID = "different-object"
	if err := VerifyHolderAttestation(kr, bad, ""); err == nil {
		t.Fatal("tampered attestation must fail signature check")
	}
}

// FIX (replay/expiry) — an expired attestation is rejected even with a valid
// signature, so a captured attestation cannot be replayed forever.
func TestAttestation_ExpiredRejected(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	kr := NewTrustKeyring()
	kr.Add("holder", pub, "domain-A")

	att := SignHolderAttestation(priv, "holder", "obj", "h", "n")
	// Force the validity window into the past (re-sign over the mutated tuple so
	// the signature is valid but the time window is stale).
	att.IssuedAt = time.Now().Add(-10 * time.Minute).Unix()
	att.ExpiresAt = time.Now().Add(-9 * time.Minute).Unix()
	att.Signature = signForTest(priv, att)
	if err := VerifyHolderAttestation(kr, att, ""); err == nil {
		t.Fatal("expired attestation must be rejected even with a valid signature")
	}
}

// FIX (revocation) — a revoked key's attestations stop verifying immediately.
func TestAttestation_RevokedKeyRejected(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	kr := NewTrustKeyring()
	kr.Add("holder", pub, "domain-A")
	att := SignHolderAttestation(priv, "holder", "obj", "h", "n")
	if err := VerifyHolderAttestation(kr, att, ""); err != nil {
		t.Fatalf("pre-revocation must verify: %v", err)
	}
	if !kr.Revoke("holder") {
		t.Fatal("Revoke should report the key was present")
	}
	if err := VerifyHolderAttestation(kr, att, ""); err == nil {
		t.Fatal("revoked key's attestation must be rejected")
	}
}

// FIX (canonical encoding) — length-prefixed fields prevent a delimiter-shift
// collision: moving bytes across the node/object boundary must change the signed
// message (so a signature for one tuple cannot validate a different tuple).
func TestAttestation_CanonicalEncodingNoCollision(t *testing.T) {
	a := HolderAttestation{NodeID: "ab", ObjectID: "c", ContentHash: "h", Nonce: "n", IssuedAt: 1, ExpiresAt: 2}
	b := HolderAttestation{NodeID: "a", ObjectID: "bc", ContentHash: "h", Nonce: "n", IssuedAt: 1, ExpiresAt: 2}
	if string(attestationMessage(a)) == string(attestationMessage(b)) {
		t.Fatal("length-prefixed encoding must distinguish (ab,c) from (a,bc)")
	}
}

// FIX 2 — the index only records verified claims; a liar cannot populate it.
func TestAttestation_IndexRejectsLiar(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	kr := NewTrustKeyring()
	kr.Add("honest", pub, "domain-A")
	ix := NewAttestationIndex()

	good := SignHolderAttestation(priv, "honest", "obj", "h1", "n1")
	if err := ix.Record(kr, good); err != nil {
		t.Fatalf("valid attestation must record: %v", err)
	}
	if h := ix.VerifiedHolders("obj"); len(h) != 1 || h[0] != "honest" {
		t.Fatalf("verified holder must be indexed, got %v", h)
	}

	// A liar signs with a key not in the keyring → record must fail, index clean.
	_, liarPriv, _ := ed25519.GenerateKey(nil)
	liar := SignHolderAttestation(liarPriv, "liar", "obj", "h1", "n2")
	if err := ix.Record(kr, liar); err == nil {
		t.Fatal("liar (unknown key) must not record")
	}
	for _, h := range ix.VerifiedHolders("obj") {
		if h == "liar" {
			t.Fatal("liar must never appear among verified holders")
		}
	}
}

// FIX 2 (resolver) — Byzantine holder lie: an unverified claim resolves only as
// an advisory hint (Verified=false); a properly attested holder is Verified=true.
func TestResolve_ByzantineHolderNotVerified(t *testing.T) {
	m := buildMeshForTest(t, "self")
	m.registry.Register(&Peer{NodeID: "liar", Address: "liar:8787", LastSeen: time.Now()})
	store := NewCRDTStore("self")
	kr := NewTrustKeyring()
	ix := NewAttestationIndex()
	m.AttachConvergence(store, nil)
	m.AttachAttestation(kr, ix)

	// Liar asserts holding via the unauthenticated anti-entropy hint only.
	store.RecordPeerSnapshot("liar", []CRDTObject{{ID: "secret"}})

	r := m.Resolve("secret")
	if r.Hops != 1 || r.Holder != "liar" {
		t.Fatalf("hint still produces a route, got hops=%d holder=%q", r.Hops, r.Holder)
	}
	if r.Verified {
		t.Fatal("unattested holder must NOT be marked Verified (verify-on-fetch)")
	}

	// Now a properly keyed peer presents a valid attestation → Verified.
	pub, priv, _ := ed25519.GenerateKey(nil)
	kr.Add("trusted", pub, "domain-A")
	m.registry.Register(&Peer{NodeID: "trusted", Address: "trusted:8787", LastSeen: time.Now()})
	att := SignHolderAttestation(priv, "trusted", "secret", "h", "n")
	if err := ix.Record(kr, att); err != nil {
		t.Fatalf("record valid attestation: %v", err)
	}
	r2 := m.Resolve("secret")
	if !r2.Verified || r2.Holder != "trusted" {
		t.Fatalf("attested holder must be Verified and preferred, got verified=%v holder=%q", r2.Verified, r2.Holder)
	}
}

// FIX 2 (verify-on-fetch) — a holder that attested content hash H but serves
// different bytes is caught: the contradicting object is rejected (not merged)
// and the liar is not credited with holding it.
func TestReceiveSnapshot_VerifyOnFetchRejectsLyingContent(t *testing.T) {
	m := buildMeshForTest(t, "self")
	store := NewCRDTStore("self")
	kr := NewTrustKeyring()
	ix := NewAttestationIndex()
	m.AttachConvergence(store, nil)
	m.AttachAttestation(kr, ix)

	pub, priv, _ := ed25519.GenerateKey(nil)
	kr.Add("holder", pub, "domain-A")

	// Holder commits to the hash of the TRUE object.
	truth := CRDTObject{ID: "intel", Value: "real-coords", Version: VersionVector{"holder": 1}}
	att := SignHolderAttestation(priv, "holder", "intel", ContentHash(truth), "n1")
	if err := ix.Record(kr, att); err != nil {
		t.Fatalf("record attestation: %v", err)
	}

	// Holder then serves DIFFERENT bytes under the same id+version (a lie).
	lie := CRDTObject{ID: "intel", Value: "ATTACKER-COORDS", Version: VersionVector{"holder": 1}}
	rejected := m.ReceiveSnapshot("holder", []CRDTObject{lie})
	if len(rejected) != 1 || rejected[0] != "intel" {
		t.Fatalf("lying content must be rejected on fetch, got rejected=%v", rejected)
	}
	if store.Has("intel") {
		t.Fatal("rejected object must NOT be merged into the local store")
	}

	// The TRUE content (matching the attestation) is accepted.
	if r := m.ReceiveSnapshot("holder", []CRDTObject{truth}); len(r) != 0 {
		t.Fatalf("attested-matching content must be accepted, got rejected=%v", r)
	}
	if !store.Has("intel") {
		t.Fatal("verified content must be merged")
	}
}

// FIX 3 — eclipse: three structurally-disjoint relays in ONE trust domain give
// trust-diverse k = 1; spreading them across domains restores it.
func TestReachBack_TrustDiversityClosesEclipse(t *testing.T) {
	m := buildMeshForTest(t, "self")
	for _, r := range []string{"x", "y", "z"} {
		m.registry.Register(&Peer{NodeID: r, Address: r + ":8787", LastSeen: time.Now()})
	}
	m.registry.Register(&Peer{NodeID: "gemma", Address: "gemma:8787", LastSeen: time.Now()})
	g := NewPeerGraph()
	for _, r := range []string{"x", "y", "z"} {
		g.AddEdge("self", r)
		g.AddEdge("gemma", r)
	}
	m.AttachConvergence(nil, g)
	kr := NewTrustKeyring()
	for _, r := range []string{"x", "y", "z"} {
		pub, _, _ := ed25519.GenerateKey(nil)
		kr.Add(r, pub, "adversary") // all one hostile domain
	}
	m.AttachAttestation(kr, NewAttestationIndex())
	plan := m.PlanReachBack("gemma")
	if plan.K != 3 {
		t.Fatalf("structural k must still be 3, got %d", plan.K)
	}
	if plan.TrustDiverseK != 1 || plan.TrustFloorSatisfied {
		t.Fatalf("eclipse: trust-diverse k must be 1 and trust floor unmet, got tdk=%d tfs=%v",
			plan.TrustDiverseK, plan.TrustFloorSatisfied)
	}
}

func TestContentHash_StableAndSensitive(t *testing.T) {
	a := CRDTObject{ID: "o", Value: "v", Version: VersionVector{"n": 1}}
	if ContentHash(a) != ContentHash(a) {
		t.Fatal("content hash must be stable")
	}
	b := a
	b.Value = "w"
	if ContentHash(a) == ContentHash(b) {
		t.Fatal("different value must change the hash")
	}
	c := a
	c.Version = VersionVector{"n": 2}
	if ContentHash(a) == ContentHash(c) {
		t.Fatal("different version must change the hash")
	}
}

// signForTest re-signs an attestation's canonical message (used to construct a
// valid-signature-but-stale-window attestation for the expiry test).
func signForTest(priv ed25519.PrivateKey, a HolderAttestation) string {
	return base64.StdEncoding.EncodeToString(ed25519.Sign(priv, attestationMessage(a)))
}
