package mesh

import (
	"crypto/ed25519"
	"encoding/base64"
	"testing"
	"time"
)

// An EA-issued cert verifies against the EA public key and admits the member with
// the certified domain — the asymmetric admission path.
func TestEnrollment_IssueVerifyAdmit(t *testing.T) {
	ea, err := NewEnrollmentAuthority()
	if err != nil {
		t.Fatalf("new EA: %v", err)
	}
	memberPub, _, _ := ed25519.GenerateKey(nil)
	cert := ea.Issue("node-1", memberPub, "alpha-company", 0)

	if _, err := VerifyEnrollmentCert(ea.PublicKey(), cert); err != nil {
		t.Fatalf("valid cert must verify: %v", err)
	}
	kr := NewTrustKeyring()
	if err := kr.AdmitFromCert(ea.PublicKey(), cert); err != nil {
		t.Fatalf("admit must succeed: %v", err)
	}
	if got := kr.Domain("node-1"); got != "alpha-company" {
		t.Fatalf("certified domain must be applied, got %q", got)
	}
	if _, ok := kr.PublicKey("node-1"); !ok {
		t.Fatal("member key must be in the keyring after admit")
	}
}

// A cert signed by a DIFFERENT (rogue) authority must NOT verify against the real
// EA — capturing a member node (which never holds the EA key) cannot mint members.
func TestEnrollment_RogueAuthorityRejected(t *testing.T) {
	realEA, _ := NewEnrollmentAuthority()
	rogue, _ := NewEnrollmentAuthority()
	memberPub, _, _ := ed25519.GenerateKey(nil)

	// Rogue tries to enroll a Sybil identity in a domain of its choosing.
	forged := rogue.Issue("sybil", memberPub, "alpha-company", 0)
	if _, err := VerifyEnrollmentCert(realEA.PublicKey(), forged); err == nil {
		t.Fatal("cert from a non-EA key must be rejected (no Sybil minting)")
	}
	kr := NewTrustKeyring()
	if err := kr.AdmitFromCert(realEA.PublicKey(), forged); err == nil {
		t.Fatal("admit of a rogue-signed cert must fail")
	}
	if _, ok := kr.PublicKey("sybil"); ok {
		t.Fatal("Sybil identity must never enter the keyring")
	}
}

// A tampered cert (domain changed after signing) must fail — so an adversary
// cannot self-promote its certified domain to defeat trust-diversity (#290).
func TestEnrollment_TamperedDomainRejected(t *testing.T) {
	ea, _ := NewEnrollmentAuthority()
	memberPub, _, _ := ed25519.GenerateKey(nil)
	cert := ea.Issue("node-1", memberPub, "bravo-platoon", 0)

	tampered := cert
	tampered.Domain = "alpha-company" // try to claim a different domain
	if _, err := VerifyEnrollmentCert(ea.PublicKey(), tampered); err == nil {
		t.Fatal("tampered domain must break the EA signature")
	}
}

// An expired cert is rejected (validity window enforced).
func TestEnrollment_ExpiredRejected(t *testing.T) {
	ea, _ := NewEnrollmentAuthority()
	memberPub, _, _ := ed25519.GenerateKey(nil)
	// Issue with a tiny TTL already in the past via direct construction + sign.
	cert := ea.Issue("node-1", memberPub, "alpha", time.Hour)
	cert.NotBefore = time.Now().Add(-2 * time.Hour).Unix()
	cert.NotAfter = time.Now().Add(-1 * time.Hour).Unix()
	// Re-sign so signature is valid but window is stale.
	cert.Signature = eaSignForTest(ea, cert)
	if _, err := VerifyEnrollmentCert(ea.PublicKey(), cert); err == nil {
		t.Fatal("expired cert must be rejected")
	}
}

// EA persists across processes via its private key.
func TestEnrollment_AuthorityFromKey(t *testing.T) {
	ea, _ := NewEnrollmentAuthority()
	ea2 := EnrollmentAuthorityFromKey(ea.priv)
	memberPub, _, _ := ed25519.GenerateKey(nil)
	cert := ea2.Issue("n", memberPub, "d", 0)
	if _, err := VerifyEnrollmentCert(ea.PublicKey(), cert); err != nil {
		t.Fatalf("cert from reconstructed EA must verify against original pub: %v", err)
	}
}

func eaSignForTest(ea *EnrollmentAuthority, c EnrollmentCert) string {
	return base64.StdEncoding.EncodeToString(ed25519.Sign(ea.priv, enrollmentMessage(c)))
}
