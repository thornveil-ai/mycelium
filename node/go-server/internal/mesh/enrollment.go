// Package mesh — asymmetric admission: enrollment certificates.
//
// THE GAP THIS CLOSES (security review, CRITICAL #304 + MAJOR #290):
//   Admission was a single mesh-wide HMAC SYMMETRIC secret held by every node.
//   Consequences:
//     * ANY admitted node could mint invites for ANY new identity → capturing
//       one node leaks the secret → unlimited Sybil identities.
//     * Trust domains were operator-typed strings with no cryptographic binding,
//       so the eclipse/trust-diversity defense reduced to "did the operator type
//       three different words" — an adversary controlling admission defeats it.
//
// THE FIX:
//   An ENROLLMENT AUTHORITY (EA) holds an ed25519 *signing* key; its PUBLIC key
//   is the mesh's root of trust, distributed to all members (it is public, so a
//   captured node leaks nothing that lets it mint identities). The EA issues an
//   EnrollmentCert binding (nodeID, member pubkey, trust-domain, validity window),
//   signed by the EA. A joining node presents its cert; any member verifies it
//   against the EA public key and adds the member to its TrustKeyring with the
//   CERTIFIED domain. "Can join" (hold a cert) is now separate from "can authorize
//   joins" (hold the EA private key, which ordinary nodes never have).
//
//   This makes trust domains cryptographically certified (closing #290): a node's
//   domain is whatever the EA signed, not whatever string it self-asserts, so
//   trust-diversity counting is meaningful against an adversary that does not hold
//   the EA key.
//
// Capture model: capturing a member node yields that member's own key + its cert
// — NOT the EA private key — so the adversary cannot mint NEW identities or assign
// itself fresh domains. This is the asymmetric improvement over the shared secret.

package mesh

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"time"
)

// defaultEnrollmentTTL is the default validity period of an enrollment cert.
const defaultEnrollmentTTL = 90 * 24 * time.Hour

// EnrollmentCert is an EA-signed binding of a member identity to a public key and
// a trust domain, valid within [NotBefore, NotAfter]. The signature is ed25519 by
// the EA over the canonical, length-prefixed encoding of all fields.
type EnrollmentCert struct {
	NodeID    string `json:"node_id"`
	PubKey    string `json:"pub_key"`    // base64 ed25519 member public key
	Domain    string `json:"domain"`     // CERTIFIED trust domain (org/echelon)
	NotBefore int64  `json:"not_before"` // unix seconds
	NotAfter  int64  `json:"not_after"`  // unix seconds
	Signature string `json:"signature"`  // base64 ed25519 by the EA
}

// enrollmentMessage is the canonical, length-prefixed signed byte sequence.
func enrollmentMessage(c EnrollmentCert) []byte {
	b := []byte("mycelium-enroll-v1")
	b = canonicalField(b, c.NodeID)
	b = canonicalField(b, c.PubKey)
	b = canonicalField(b, c.Domain)
	var t [16]byte
	binary.BigEndian.PutUint64(t[0:8], uint64(c.NotBefore))
	binary.BigEndian.PutUint64(t[8:16], uint64(c.NotAfter))
	return append(b, t[:]...)
}

// EnrollmentAuthority holds the EA signing key and issues member certificates.
// In production the EA private key lives only on the issuing host (an admin
// machine / HSM), NOT on ordinary mesh nodes — that asymmetry is the whole point.
type EnrollmentAuthority struct {
	priv ed25519.PrivateKey
	pub  ed25519.PublicKey
}

// NewEnrollmentAuthority generates a fresh EA keypair.
func NewEnrollmentAuthority() (*EnrollmentAuthority, error) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		return nil, err
	}
	return &EnrollmentAuthority{priv: priv, pub: pub}, nil
}

// EnrollmentAuthorityFromKey wraps an existing EA private key (e.g. loaded from
// an admin keystore) so issuance survives across processes.
func EnrollmentAuthorityFromKey(priv ed25519.PrivateKey) *EnrollmentAuthority {
	return &EnrollmentAuthority{priv: priv, pub: priv.Public().(ed25519.PublicKey)}
}

// PublicKey returns the EA public key — the mesh root of trust to distribute to
// members. Safe to publish; it cannot mint or sign anything.
func (ea *EnrollmentAuthority) PublicKey() ed25519.PublicKey { return ea.pub }

// Issue signs an enrollment cert binding nodeID → memberPub in the given domain,
// valid for ttl from now (defaultEnrollmentTTL when ttl<=0).
func (ea *EnrollmentAuthority) Issue(nodeID string, memberPub ed25519.PublicKey, domain string, ttl time.Duration) EnrollmentCert {
	if ttl <= 0 {
		ttl = defaultEnrollmentTTL
	}
	now := time.Now()
	c := EnrollmentCert{
		NodeID:    nodeID,
		PubKey:    base64.StdEncoding.EncodeToString(memberPub),
		Domain:    domain,
		NotBefore: now.Unix(),
		NotAfter:  now.Add(ttl).Unix(),
	}
	c.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(ea.priv, enrollmentMessage(c)))
	return c
}

// VerifyEnrollmentCert checks a cert against the EA public key: valid signature,
// within the validity window (with skew tolerance), and a well-formed member key.
// Returns the decoded member public key on success.
func VerifyEnrollmentCert(eaPub ed25519.PublicKey, c EnrollmentCert) (ed25519.PublicKey, error) {
	sig, err := base64.StdEncoding.DecodeString(c.Signature)
	if err != nil {
		return nil, fmt.Errorf("enroll: bad signature encoding: %w", err)
	}
	if !ed25519.Verify(eaPub, enrollmentMessage(c), sig) {
		return nil, fmt.Errorf("enroll: EA signature verification failed for %q", c.NodeID)
	}
	now := time.Now()
	if c.NotAfter > 0 && now.After(time.Unix(c.NotAfter, 0).Add(attestationSkew)) {
		return nil, fmt.Errorf("enroll: cert expired for %q", c.NodeID)
	}
	if c.NotBefore > 0 && now.Before(time.Unix(c.NotBefore, 0).Add(-attestationSkew)) {
		return nil, fmt.Errorf("enroll: cert not yet valid for %q", c.NodeID)
	}
	memberPub, err := base64.StdEncoding.DecodeString(c.PubKey)
	if err != nil || len(memberPub) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("enroll: bad member public key for %q", c.NodeID)
	}
	return ed25519.PublicKey(memberPub), nil
}

// AdmitFromCert verifies an enrollment cert against the EA public key and, on
// success, adds the member to the keyring with the CERTIFIED domain — so the
// trust-domain used by trust-diversity is EA-signed, not self-asserted. This is
// the admission path that replaces "any node mints invites". Returns an error
// (and admits nothing) if the cert does not verify.
func (kr *TrustKeyring) AdmitFromCert(eaPub ed25519.PublicKey, c EnrollmentCert) error {
	memberPub, err := VerifyEnrollmentCert(eaPub, c)
	if err != nil {
		return err
	}
	kr.Add(c.NodeID, memberPub, c.Domain)
	return nil
}
