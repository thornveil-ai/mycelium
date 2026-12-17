// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
// SPDX-License-Identifier: LicenseRef-Proprietary

package assurance

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"testing"

	"github.com/jeranaias/mycelium/internal/mesh"
	bengine "github.com/thornveil-ai/basidium/engine"
	"github.com/thornveil-ai/basidium/trust"
)

type keyset map[string]ed25519.PrivateKey

func enroll(t *testing.T, kr *mesh.TrustKeyring, keys keyset, id, domain string) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	kr.Add(id, pub, domain)
	keys[id] = priv
}

// signedBy builds a report and attaches a HolderAttestation produced with `priv`,
// claiming identity `src` over `obj`/`val`.
func signedBy(t *testing.T, priv ed25519.PrivateKey, obj, src, val, risk, nonce string) trust.Report {
	att := mesh.SignHolderAttestation(priv, src, obj, ContentHash(val), nonce)
	raw, err := json.Marshal(att)
	if err != nil {
		t.Fatal(err)
	}
	return trust.Report{ObjectID: obj, SourceID: src, Value: val, Risks: []string{risk}, Attestation: raw}
}

// signed is the honest path: signed by the source's own enrolled key.
func signed(t *testing.T, keys keyset, obj, src, val, risk string) trust.Report {
	return signedBy(t, keys[src], obj, src, val, risk, src+"|"+obj+"|"+val)
}

// Headline: hardened, attested Basidium over the live Mycelium trust root.
func TestMeshHarness_BasidiumOverMycelium(t *testing.T) {
	kr := mesh.NewTrustKeyring()
	keys := keyset{}
	for _, id := range []string{"alpha", "bravo", "charlie"} {
		enroll(t, kr, keys, id, id)
	}
	bus := NewMeshBus(mesh.NewCRDTStore("excon"))
	e := bengine.New(bus, &MeshAttestor{KR: kr}, trust.Config{Floor: 3})

	// Clean: 3 enrolled, fate-diverse, correctly-signed -> TRUSTED.
	_ = bus.Publish(signed(t, keys, "trk-clean", "alpha", "grid-9", "rf"))
	_ = bus.Publish(signed(t, keys, "trk-clean", "bravo", "grid-9", "satcom"))
	_ = bus.Publish(signed(t, keys, "trk-clean", "charlie", "grid-9", "manet"))
	if a, _ := e.AssessObject("trk-clean"); a.Verdict != trust.Trusted {
		t.Fatalf("clean signed corroboration -> TRUSTED, got %s %v", a.Verdict, a.Reasons)
	}

	// Sybil at admission: 5 UN-enrolled identities sign with their own ad-hoc keys.
	// Unknown signer -> all rejected -> UNTRUSTED.
	for _, s := range []string{"sybil1", "sybil2", "sybil3", "sybil4", "sybil5"} {
		_, priv, _ := ed25519.GenerateKey(rand.Reader)
		_ = bus.Publish(signedBy(t, priv, "trk-sybil", s, "grid-FAKE", "rf", s))
	}
	if a, _ := e.AssessObject("trk-sybil"); a.Verdict == trust.Trusted {
		t.Fatalf("unenrolled Sybil flood must be rejected, got %s", a.Verdict)
	}

	// Jam: 3 enrolled, correctly signed, but all on one band -> collapse to 1.
	_ = bus.Publish(signed(t, keys, "trk-jam", "alpha", "grid-7", "rf"))
	_ = bus.Publish(signed(t, keys, "trk-jam", "bravo", "grid-7", "rf"))
	_ = bus.Publish(signed(t, keys, "trk-jam", "charlie", "grid-7", "rf"))
	if a, _ := e.AssessObject("trk-jam"); a.Verdict == trust.Trusted {
		t.Fatalf("single-band corroboration must NOT be TRUSTED, got %s", a.Verdict)
	}
}

// #1 Unsigned reports cannot be trusted even from would-be-enrolled identities.
func TestMeshHarness_UnsignedRejected(t *testing.T) {
	kr := mesh.NewTrustKeyring()
	keys := keyset{}
	for _, id := range []string{"alpha", "bravo", "charlie"} {
		enroll(t, kr, keys, id, id)
	}
	bus := NewMeshBus(mesh.NewCRDTStore("excon"))
	e := bengine.New(bus, &MeshAttestor{KR: kr}, trust.Config{Floor: 3})
	// No Attestation attached.
	_ = bus.Publish(trust.Report{ObjectID: "o", SourceID: "alpha", Value: "v", Risks: []string{"rf"}})
	_ = bus.Publish(trust.Report{ObjectID: "o", SourceID: "bravo", Value: "v", Risks: []string{"satcom"}})
	_ = bus.Publish(trust.Report{ObjectID: "o", SourceID: "charlie", Value: "v", Risks: []string{"manet"}})
	if a, _ := e.AssessObject("o"); a.Verdict == trust.Trusted {
		t.Fatalf("unsigned reports must not be TRUSTED, got %s", a.Verdict)
	}
}

// #1 A report claiming to be an enrolled identity but signed by a DIFFERENT key is
// rejected (forged signature).
func TestMeshHarness_ForgedSignatureRejected(t *testing.T) {
	kr := mesh.NewTrustKeyring()
	keys := keyset{}
	for _, id := range []string{"alpha", "bravo", "charlie"} {
		enroll(t, kr, keys, id, id)
	}
	att := &MeshAttestor{KR: kr}
	_, mallory, _ := ed25519.GenerateKey(rand.Reader)
	forged := signedBy(t, mallory, "o", "alpha", "v", "rf", "n") // claims alpha, signed by mallory
	if att.Verify(forged) {
		t.Fatal("a report claiming alpha but signed by another key must be rejected")
	}
	// And the honest one verifies.
	if !att.Verify(signed(t, keys, "o", "alpha", "v", "rf")) {
		t.Fatal("alpha's own signature must verify")
	}
}

// #1 A valid attestation over the original value is rejected once the value is changed
// (tamper), and cannot be lifted onto a different source/object (cross-binding).
func TestMeshHarness_TamperAndCrossBindingRejected(t *testing.T) {
	kr := mesh.NewTrustKeyring()
	keys := keyset{}
	enroll(t, kr, keys, "alpha", "rf")
	att := &MeshAttestor{KR: kr}

	good := signed(t, keys, "o", "alpha", "grid-TRUE", "rf")
	if !att.Verify(good) {
		t.Fatal("baseline must verify")
	}

	tampered := good
	tampered.Value = "grid-LIE" // signature no longer matches content hash
	if att.Verify(tampered) {
		t.Fatal("tampered value must be rejected")
	}

	wrongObject := good
	wrongObject.ObjectID = "other-object" // attestation bound to "o"
	if att.Verify(wrongObject) {
		t.Fatal("attestation lifted onto another object must be rejected")
	}

	wrongSource := good
	wrongSource.SourceID = "bravo" // attestation bound to alpha
	if att.Verify(wrongSource) {
		t.Fatal("attestation lifted onto another source must be rejected")
	}
}

// Revocation flows through: a revoked corroborator's attestation stops verifying.
func TestMeshHarness_RevocationDropsTrust(t *testing.T) {
	kr := mesh.NewTrustKeyring()
	keys := keyset{}
	for _, id := range []string{"alpha", "bravo", "charlie"} {
		enroll(t, kr, keys, id, id)
	}
	bus := NewMeshBus(mesh.NewCRDTStore("excon"))
	e := bengine.New(bus, &MeshAttestor{KR: kr}, trust.Config{Floor: 3})

	_ = bus.Publish(signed(t, keys, "trk", "alpha", "grid-1", "rf"))
	_ = bus.Publish(signed(t, keys, "trk", "bravo", "grid-1", "satcom"))
	_ = bus.Publish(signed(t, keys, "trk", "charlie", "grid-1", "manet"))
	if a, _ := e.AssessObject("trk"); a.Verdict != trust.Trusted {
		t.Fatalf("pre-revoke must be TRUSTED, got %s", a.Verdict)
	}

	kr.Revoke("charlie")
	if a, _ := e.AssessObject("trk"); a.Verdict == trust.Trusted {
		t.Fatalf("post-revoke: charlie's attestation must stop verifying -> not TRUSTED, got %s", a.Verdict)
	}
}
