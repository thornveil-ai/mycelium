// Package mesh — attestation layer: closing the trust boundary.
//
// The convergence layer (energy, Menger k, spectral gap, resolver, reach-back)
// measures AGREEMENT and STRUCTURE faithfully, but it trusted what peers
// REPORTED. An adversarial sweep found three gaps, all of that one class:
//
//   GAP 1  False convergence: a Byzantine peer echoes our version vector with a
//          DIFFERENT payload. Version-vector equality alone read E=0 — forged
//          agreement.
//   GAP 2  Byzantine holder lie: a peer claims (via anti-entropy) to hold an
//          object it does not. The resolver returned a 1-hop route to the liar,
//          unverified.
//   GAP 3  Eclipse: a node's k disjoint paths are structurally disjoint (Menger
//          k=3) but every relay is adversary-controlled. k counted STRUCTURE,
//          not TRUST.
//
// This file closes all three:
//
//   FIX 1  Content hashing. Every replicated object carries a content hash bound
//          to (id, value, version). DetectForgeries flags any peer object whose
//          version vector matches ours but whose content hash does not — forged
//          agreement is now detectable, and VerifiedConverged refuses to report
//          converged while any forgery is present.
//   FIX 2  Signed holder attestations. A peer proves it holds an object by
//          signing (node_id, object_id, content_hash, nonce) with its ed25519
//          key. The resolver verifies the attestation against a trust keyring
//          before marking a holder Verified; unverified claims are demoted.
//   FIX 3  Trust domains. Each peer identity carries a trust domain. Path/holder
//          selection counts TRUST-DIVERSE paths (distinct domains) alongside
//          structural k, so three hostile relays in one domain count as trust-k=1
//          even when structural k=3.

package mesh

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"sort"
	"sync"
	"time"
)

// attestationDefaultTTL is how long a holder attestation is valid after issue.
// Past this (plus skew) it is rejected, so a captured attestation cannot be
// replayed forever; honest holders re-attest on their gossip cadence.
const attestationDefaultTTL = 2 * time.Minute

// attestationSkew tolerates modest clock disagreement between signer and verifier.
const attestationSkew = 30 * time.Second

// canonicalField appends a length-prefixed field to b: 8-byte big-endian length
// then the raw bytes. Length-prefixing (vs the old delimiter-joined Sprintf)
// makes the signed message injective in its fields, so an attacker cannot shift
// bytes across field boundaries to forge a different logical tuple with the same
// signed bytes.
func canonicalField(b []byte, s string) []byte {
	var n [8]byte
	binary.BigEndian.PutUint64(n[:], uint64(len(s)))
	b = append(b, n[:]...)
	return append(b, s...)
}

// ---------------------------------------------------------------------------
// FIX 1: content hashing — detect forged version-vector echoes
// ---------------------------------------------------------------------------

// ContentHash binds an object's payload to its version vector. Two replicas that
// are genuinely the same write produce the same hash; a forger who echoes the
// version vector but ships a different Value produces a different hash.
func ContentHash(o CRDTObject) string {
	h := sha256.New()
	h.Write([]byte(o.ID))
	h.Write([]byte{0})
	h.Write([]byte(o.Value))
	h.Write([]byte{0})
	// Version vector in deterministic key order.
	keys := make([]string, 0, len(o.Version))
	for k := range o.Version {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var ctr [8]byte
	for _, k := range keys {
		h.Write([]byte(k))
		binary.BigEndian.PutUint64(ctr[:], o.Version[k])
		h.Write(ctr[:])
	}
	return base64.RawStdEncoding.EncodeToString(h.Sum(nil))
}

// DetectForgeries returns the IDs of peer objects whose version vector is
// identical to the local replica's (claiming "we agree") but whose content hash
// differs (the payloads do NOT actually match) — i.e. forged convergence. An
// empty result means no forged agreement was detected against this peer.
func (s *CRDTStore) DetectForgeries(peer []CRDTObject) []string {
	s.mu.RLock()
	local := make(map[string]CRDTObject, len(s.objects))
	for id, o := range s.objects {
		local[id] = o
	}
	s.mu.RUnlock()

	var forged []string
	for _, p := range peer {
		lo, ok := local[p.ID]
		if !ok {
			continue
		}
		// Same version vector but different content = forgery.
		if lo.Version.Equal(p.Version) && ContentHash(lo) != ContentHash(p) {
			forged = append(forged, p.ID)
		}
	}
	sort.Strings(forged)
	return forged
}

// VerifiedConverged reports whether this node is genuinely converged with a peer
// snapshot: zero divergence energy AND no forged-agreement objects. This is the
// honest convergence predicate the gauge should trust under adversarial
// conditions, replacing the bare E==0 check.
func (s *CRDTStore) VerifiedConverged(peer []CRDTObject) (bool, []string) {
	forged := s.DetectForgeries(peer)
	if len(forged) > 0 {
		return false, forged
	}
	return s.ObjectDivergence(peer) == 0, nil
}

// ---------------------------------------------------------------------------
// FIX 3: trust keyring — peer public keys + trust domains
// ---------------------------------------------------------------------------

// TrustKeyring maps node IDs to their ed25519 public key and trust domain. It is
// the local node's view of "who is who," populated at admission (invite token /
// mTLS certificate). A peer with no entry is untrusted: its attestations cannot
// verify and its trust domain is unknown.
type TrustKeyring struct {
	mu      sync.RWMutex
	keys    map[string]ed25519.PublicKey
	domains map[string]string
	// revoked retains the public keys of revoked authors so that self-proving
	// fraud certificates (equivocation proofs) authored by a now-revoked key
	// remain verifiable by any third party. Revocation removes a key from `keys`
	// (no new accepted writes/attestations) but must NOT make past fraud
	// unprovable — accountability is the point.
	revoked map[string]ed25519.PublicKey
}

// NewTrustKeyring returns an empty keyring.
func NewTrustKeyring() *TrustKeyring {
	return &TrustKeyring{
		keys:    make(map[string]ed25519.PublicKey),
		domains: make(map[string]string),
		revoked: make(map[string]ed25519.PublicKey),
	}
}

// Add registers a peer's public key and trust domain. domain may be "" if
// unknown (the peer then never contributes trust diversity).
//
// HONESTY NOTE: the domain is currently caller-asserted at admission, NOT
// cryptographically certified. Trust-diversity counting (TrustDiversity) is
// therefore only as sound as the admission process that assigns domains — an
// adversary who controls admission, or obtains identities labelled with distinct
// domains, defeats it. Binding domains to a certified identity (PKI/cross-org CA)
// is tracked separately; until then trust-diversity is an operator-assisted
// signal, not a cryptographic guarantee.
func (kr *TrustKeyring) Add(nodeID string, pub ed25519.PublicKey, domain string) {
	kr.mu.Lock()
	defer kr.mu.Unlock()
	kr.keys[nodeID] = pub
	if domain != "" {
		kr.domains[nodeID] = domain
	}
}

// Revoke removes a node's key and trust domain from the keyring. After revocation
// the node's attestations no longer verify (unknown signer), so a compromised or
// evicted identity cannot keep attesting. Invite tokens already expire; this gives
// identities the same finiteness. Returns true if the node was present.
func (kr *TrustKeyring) Revoke(nodeID string) bool {
	kr.mu.Lock()
	defer kr.mu.Unlock()
	k, had := kr.keys[nodeID]
	if had {
		// Keep the key for fraud-proof verification (see `revoked` field).
		kr.revoked[nodeID] = k
	}
	delete(kr.keys, nodeID)
	delete(kr.domains, nodeID)
	return had
}

// PublicKey returns the registered key for a node (nil, false if absent).
func (kr *TrustKeyring) PublicKey(nodeID string) (ed25519.PublicKey, bool) {
	kr.mu.RLock()
	defer kr.mu.RUnlock()
	k, ok := kr.keys[nodeID]
	return k, ok
}

// VerifyingKey returns a node's public key whether it is currently active OR
// revoked. Use this ONLY to verify accountable, self-proving artifacts (e.g. an
// equivocation fraud certificate) that must remain checkable after the author is
// revoked. It must NOT be used to admit new writes/attestations — that path uses
// PublicKey, which excludes revoked keys.
func (kr *TrustKeyring) VerifyingKey(nodeID string) (ed25519.PublicKey, bool) {
	kr.mu.RLock()
	defer kr.mu.RUnlock()
	if k, ok := kr.keys[nodeID]; ok {
		return k, true
	}
	k, ok := kr.revoked[nodeID]
	return k, ok
}

// Domain returns the trust domain for a node ("" if unknown).
func (kr *TrustKeyring) Domain(nodeID string) string {
	kr.mu.RLock()
	defer kr.mu.RUnlock()
	return kr.domains[nodeID]
}

// TrustDiversity returns the number of DISTINCT, KNOWN trust domains spanned by
// the given node set. Nodes with an unknown domain do not count. This is the
// trust-disjoint path count: three relays in one domain (or all unknown) yield
// 1 (or 0), even if they are structurally vertex-disjoint.
func (kr *TrustKeyring) TrustDiversity(nodeIDs []string) int {
	kr.mu.RLock()
	defer kr.mu.RUnlock()
	seen := map[string]struct{}{}
	for _, id := range nodeIDs {
		if d := kr.domains[id]; d != "" {
			seen[d] = struct{}{}
		}
	}
	return len(seen)
}

// ---------------------------------------------------------------------------
// FIX 2: signed holder attestations — verify-on-fetch
// ---------------------------------------------------------------------------

// HolderAttestation is a peer's signed claim that it holds a specific version of
// an object. The signature is ed25519 over the canonical, length-prefixed
// (node_id, object_id, content_hash, nonce, issued_at, expires_at) tuple, so a
// peer cannot claim to hold something whose content hash it does not know, cannot
// have its claim replayed for a different object, and the claim EXPIRES (a
// captured attestation cannot be replayed forever).
type HolderAttestation struct {
	NodeID      string `json:"node_id"`
	ObjectID    string `json:"object_id"`
	ContentHash string `json:"content_hash"`
	Nonce       string `json:"nonce"`
	IssuedAt    int64  `json:"issued_at"`  // unix seconds
	ExpiresAt   int64  `json:"expires_at"` // unix seconds
	Signature   string `json:"signature"`  // base64 ed25519 over canonical tuple
}

// attestationMessage is the canonical, length-prefixed signed byte sequence.
func attestationMessage(a HolderAttestation) []byte {
	b := []byte("mycelium-holder-v2")
	b = canonicalField(b, a.NodeID)
	b = canonicalField(b, a.ObjectID)
	b = canonicalField(b, a.ContentHash)
	b = canonicalField(b, a.Nonce)
	var t [16]byte
	binary.BigEndian.PutUint64(t[0:8], uint64(a.IssuedAt))
	binary.BigEndian.PutUint64(t[8:16], uint64(a.ExpiresAt))
	return append(b, t[:]...)
}

// SignHolderAttestation produces a signed, time-bound claim that nodeID holds
// objectID with the given content hash, valid for attestationDefaultTTL from now.
// priv is the node's ed25519 private key. (Signature kept stable for callers; the
// issued/expires window is filled in automatically.)
func SignHolderAttestation(priv ed25519.PrivateKey, nodeID, objectID, contentHash, nonce string) HolderAttestation {
	now := time.Now()
	att := HolderAttestation{
		NodeID:      nodeID,
		ObjectID:    objectID,
		ContentHash: contentHash,
		Nonce:       nonce,
		IssuedAt:    now.Unix(),
		ExpiresAt:   now.Add(attestationDefaultTTL).Unix(),
	}
	att.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(priv, attestationMessage(att)))
	return att
}

// VerifyHolderAttestation checks an attestation against a keyring. It fails if
// the signer is unknown/revoked, the signature is invalid, the attestation is
// expired or not-yet-valid (with skew tolerance), or (when expectHash != "") the
// attested content hash does not match. A passing verification means: this known,
// non-revoked peer cryptographically committed — recently — to holding this
// object version.
func VerifyHolderAttestation(kr *TrustKeyring, att HolderAttestation, expectHash string) error {
	pub, ok := kr.PublicKey(att.NodeID)
	if !ok {
		return fmt.Errorf("attestation: unknown or revoked signer %q", att.NodeID)
	}
	sig, err := base64.StdEncoding.DecodeString(att.Signature)
	if err != nil {
		return fmt.Errorf("attestation: bad signature encoding: %w", err)
	}
	if !ed25519.Verify(pub, attestationMessage(att), sig) {
		return fmt.Errorf("attestation: signature verification failed for %q", att.NodeID)
	}
	now := time.Now()
	if att.ExpiresAt > 0 && now.After(time.Unix(att.ExpiresAt, 0).Add(attestationSkew)) {
		return fmt.Errorf("attestation: expired (exp=%d, now=%d)", att.ExpiresAt, now.Unix())
	}
	if att.IssuedAt > 0 && now.Before(time.Unix(att.IssuedAt, 0).Add(-attestationSkew)) {
		return fmt.Errorf("attestation: not yet valid (iat=%d, now=%d)", att.IssuedAt, now.Unix())
	}
	if expectHash != "" && att.ContentHash != expectHash {
		return fmt.Errorf("attestation: content hash mismatch (claimed %q want %q)", att.ContentHash, expectHash)
	}
	return nil
}

// AttestationIndex records VERIFIED holder claims: for each object ID, the set of
// peers that have presented a cryptographically valid HolderAttestation. The
// resolver consults this to return holders the local node has actually proven,
// rather than peers that merely asserted holding over an unauthenticated channel
// (the Byzantine-holder-lie gap). Recording is gated on verification, so an
// entry here is, by construction, a proven claim.
type AttestationIndex struct {
	mu sync.RWMutex
	// objectID -> nodeID -> verified attestation
	byObject map[string]map[string]HolderAttestation
}

// NewAttestationIndex returns an empty index.
func NewAttestationIndex() *AttestationIndex {
	return &AttestationIndex{byObject: make(map[string]map[string]HolderAttestation)}
}

// Record verifies an attestation against the keyring and stores it only if valid.
// Returns the verification error (nil on success). A failed verification records
// nothing — a liar cannot populate the index.
func (ix *AttestationIndex) Record(kr *TrustKeyring, att HolderAttestation) error {
	if err := VerifyHolderAttestation(kr, att, ""); err != nil {
		return err
	}
	ix.mu.Lock()
	defer ix.mu.Unlock()
	if ix.byObject[att.ObjectID] == nil {
		ix.byObject[att.ObjectID] = make(map[string]HolderAttestation)
	}
	ix.byObject[att.ObjectID][att.NodeID] = att
	return nil
}

// AttestedHash returns the content hash a specific holder committed to for an
// object, if it presented a verified attestation. (hash, true) on hit.
func (ix *AttestationIndex) AttestedHash(objectID, nodeID string) (string, bool) {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	m := ix.byObject[objectID]
	if m == nil {
		return "", false
	}
	att, ok := m[nodeID]
	if !ok {
		return "", false
	}
	return att.ContentHash, true
}

// VerifyFetchedObject is the REAL verify-on-fetch check: given content actually
// received from a holder, recompute its ContentHash and compare to the hash that
// holder cryptographically attested to. This is what makes "verify-on-fetch"
// real rather than just signature-checking a claim — a holder that attested hash
// H but serves different bytes is caught here.
//
//   - no attestation on record for (object, holder) → nil (nothing to verify
//     against; the caller treats the content as an unverified hint).
//   - attestation present and hash matches → nil (content proven correct).
//   - attestation present and hash differs → error (the holder lied about content).
func (ix *AttestationIndex) VerifyFetchedObject(holderID string, obj CRDTObject) error {
	want, ok := ix.AttestedHash(obj.ID, holderID)
	if !ok {
		return nil
	}
	if got := ContentHash(obj); got != want {
		return fmt.Errorf("verify-on-fetch: holder %q served object %q with hash %q but attested %q",
			holderID, obj.ID, got, want)
	}
	return nil
}

// VerifiedHolders returns the node IDs with a stored (already-verified)
// attestation for the object, sorted for determinism.
func (ix *AttestationIndex) VerifiedHolders(objectID string) []string {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	m := ix.byObject[objectID]
	out := make([]string, 0, len(m))
	for id := range m {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// Forget drops all attestations from a peer (e.g. on eviction).
func (ix *AttestationIndex) Forget(nodeID string) {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	for obj, m := range ix.byObject {
		delete(m, nodeID)
		if len(m) == 0 {
			delete(ix.byObject, obj)
		}
	}
}
