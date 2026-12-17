package mesh

import (
	"crypto/ed25519"
	"testing"
)

// A signed block round-trips: valid signature verifies, tampering breaks it.
func TestBlock_SignVerify(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	kr := NewTrustKeyring()
	kr.Add("alice", pub, "domain-A")

	b := SignBlock(priv, "alice", 1, "", "obj", "v1", VersionVector{"alice": 1})
	if err := VerifyBlock(kr, b); err != nil {
		t.Fatalf("valid block must verify: %v", err)
	}
	tampered := b
	tampered.Value = "v2"
	if err := VerifyBlock(kr, tampered); err == nil {
		t.Fatal("tampered block must fail verification")
	}
	// Unknown/revoked author rejected.
	kr.Revoke("alice")
	if err := VerifyBlock(kr, b); err == nil {
		t.Fatal("revoked author's block must be rejected")
	}
}

// THE core property: two contradictory blocks at the same (author, seq) are
// detected as equivocation, and the fraud proof self-verifies.
func TestBlocklace_DetectsEquivocation(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	kr := NewTrustKeyring()
	kr.Add("byz", pub, "domain-A")
	d := NewEquivocationDetector()

	// Byzantine author signs TWO different blocks at seq=1 (split-brain attack):
	// neighbor A gets value X, neighbor B gets value Y.
	blockA := SignBlock(priv, "byz", 1, "", "mission", "objective-X", VersionVector{"byz": 1})
	blockB := SignBlock(priv, "byz", 1, "", "mission", "objective-Y", VersionVector{"byz": 1})

	if _, bad := d.Observe(blockA); bad {
		t.Fatal("first block must not be flagged")
	}
	proof, bad := d.Observe(blockB)
	if !bad {
		t.Fatal("contradictory block at same (author,seq) must be flagged as equivocation")
	}
	if !d.IsEquivocator("byz") {
		t.Fatal("author must be marked an equivocator")
	}
	// The proof is self-verifying for any third party.
	if err := VerifyEquivocationProof(kr, proof); err != nil {
		t.Fatalf("fraud proof must self-verify: %v", err)
	}
}

// Re-observing the SAME block is idempotent (honest re-gossip, not equivocation).
func TestBlocklace_SameBlockIdempotent(t *testing.T) {
	_, priv, _ := ed25519.GenerateKey(nil)
	d := NewEquivocationDetector()
	b := SignBlock(priv, "alice", 1, "", "obj", "v", VersionVector{"alice": 1})
	d.Observe(b)
	if _, bad := d.Observe(b); bad {
		t.Fatal("re-observing the same block must NOT be equivocation")
	}
}

// An honest BlockWriter produces a correctly-chained, never-equivocating sequence.
func TestBlockWriter_ChainsAndNeverEquivocates(t *testing.T) {
	_, priv, _ := ed25519.GenerateKey(nil)
	w := NewBlockWriter("alice", priv)
	d := NewEquivocationDetector()

	var prev string
	for i := 0; i < 5; i++ {
		b := w.Write("obj", "v", VersionVector{"alice": uint64(i + 1)})
		if b.Seq != uint64(i+1) {
			t.Fatalf("seq must be monotonic, got %d at i=%d", b.Seq, i)
		}
		if b.PrevHash != prev {
			t.Fatalf("block %d must chain to previous hash %q, got %q", i, prev, b.PrevHash)
		}
		if _, bad := d.Observe(b); bad {
			t.Fatalf("honest chained writer must never equivocate (block %d)", i)
		}
		prev = BlockHash(b)
	}
}

// Mesh integration: ReceiveBlock revokes an equivocator and returns the proof;
// the equivocator's subsequent blocks no longer verify.
func TestMesh_ReceiveBlockRevokesEquivocator(t *testing.T) {
	m := buildMeshForTest(t, "self")
	store := NewCRDTStore("self")
	kr := NewTrustKeyring()
	m.AttachConvergence(store, nil)
	m.AttachAttestation(kr, NewAttestationIndex())

	pub, priv, _ := ed25519.GenerateKey(nil)
	kr.Add("byz", pub, "domain-A")

	a := SignBlock(priv, "byz", 1, "", "m", "X", VersionVector{"byz": 1})
	if _, bad, err := m.ReceiveBlock(a); err != nil || bad {
		t.Fatalf("first block: err=%v bad=%v", err, bad)
	}
	b := SignBlock(priv, "byz", 1, "", "m", "Y", VersionVector{"byz": 1})
	proof, bad, err := m.ReceiveBlock(b)
	if err != nil || !bad {
		t.Fatalf("equivocating block must be flagged: err=%v bad=%v", err, bad)
	}
	if proof.Author != "byz" {
		t.Fatalf("proof must name the equivocator, got %q", proof.Author)
	}
	// After revocation, a further block from byz no longer verifies.
	c := SignBlock(priv, "byz", 2, BlockHash(a), "m", "Z", VersionVector{"byz": 2})
	if _, _, err := m.ReceiveBlock(c); err == nil {
		t.Fatal("revoked equivocator's later block must be rejected")
	}
}
