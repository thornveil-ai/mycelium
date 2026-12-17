// Package mesh — Blocklace: accountable, equivocation-detecting CRDT history.
//
// THE GAP THIS CLOSES (security review, CRITICAL):
//   Bare version vectors have NO predecessor binding. A Byzantine writer can
//   send neighbor A (value=X, vv={self:1}) and neighbor B (value=Y, vv={self:2})
//   — two internally-consistent objects with DIFFERENT version vectors. Content
//   hashing (verify-on-fetch) doesn't catch this because the vectors differ; both
//   halves of the mesh converge to different truths (split brain) and each
//   reports VerifiedConverged. The convergence layer was equivocation-TOLERANT
//   but not equivocation-DETECTING.
//
// THE FIX (Almeida & Shapiro 2024, "Blocklace"; Kleppmann 2022 BFT-CRDT):
//   Each write becomes a SIGNED BLOCK carrying the author's monotonic sequence
//   number and a hash pointer to the author's PREVIOUS block. The author's blocks
//   thus form a hash-linked chain. Two blocks by the same author at the same
//   sequence number that differ are a cryptographic, self-proving certificate of
//   EQUIVOCATION — attributable to that author, verifiable by anyone, and bounded
//   (a Byzantine author can corrupt at most its own chain prefix). On detection
//   the author is excluded (trust dropped to zero via keyring revocation).
//
// This is a focused, dependency-free core: blocks wrap CRDT objects, sign them,
// and an EquivocationDetector indexes (author, seq) → blockHash to catch the
// contradiction. It composes with the existing TrustKeyring (signature verify)
// and CRDTStore (the payload). Wiring the gossip path to emit/relay blocks is the
// integration step; this layer is unit-testable in isolation.

package mesh

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"sort"
	"sync"
)

// SignedBlock is one authored, hash-chained CRDT write. The author's blocks form
// a chain via PrevHash (hash of the author's prior block; "" for the first). Seq
// is the author's monotonic sequence number. The signature covers the canonical
// encoding of every field, so neither the payload, the chain link, nor the
// sequence position can be altered without detection.
type SignedBlock struct {
	Author    string        `json:"author"`    // node ID of the writer
	Seq       uint64        `json:"seq"`       // author's monotonic sequence number
	PrevHash  string        `json:"prev_hash"` // hash of author's previous block ("" if first)
	ObjectID  string        `json:"object_id"` // the CRDT object this write targets
	Value     string        `json:"value"`     // payload
	Version   VersionVector `json:"version"`   // CRDT version vector at this write
	Signature string        `json:"signature"` // base64 ed25519 over the canonical block
}

// blockCanonical returns the deterministic, length-prefixed byte encoding signed
// and hashed. Length-prefixing makes the encoding injective in its fields.
func blockCanonical(b SignedBlock) []byte {
	out := []byte("mycelium-block-v1")
	out = canonicalField(out, b.Author)
	var seq [8]byte
	binary.BigEndian.PutUint64(seq[:], b.Seq)
	out = append(out, seq[:]...)
	out = canonicalField(out, b.PrevHash)
	out = canonicalField(out, b.ObjectID)
	out = canonicalField(out, b.Value)
	// Version vector in deterministic key order.
	keys := make([]string, 0, len(b.Version))
	for k := range b.Version {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var ctr [8]byte
	for _, k := range keys {
		out = canonicalField(out, k)
		binary.BigEndian.PutUint64(ctr[:], b.Version[k])
		out = append(out, ctr[:]...)
	}
	return out
}

// BlockHash is the content hash of a block (over the canonical encoding,
// excluding the signature so it is stable for chaining).
func BlockHash(b SignedBlock) string {
	h := sha256.Sum256(blockCanonical(b))
	return base64.RawStdEncoding.EncodeToString(h[:])
}

// SignBlock produces a signed block. priv is the author's ed25519 key.
func SignBlock(priv ed25519.PrivateKey, author string, seq uint64, prevHash, objectID, value string, version VersionVector) SignedBlock {
	b := SignedBlock{
		Author:   author,
		Seq:      seq,
		PrevHash: prevHash,
		ObjectID: objectID,
		Value:    value,
		Version:  version.Clone(),
	}
	b.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(priv, blockCanonical(b)))
	return b
}

// VerifyBlock checks a block's signature against the keyring (author must be a
// known, non-revoked key). Returns nil iff the signature is valid.
func VerifyBlock(kr *TrustKeyring, b SignedBlock) error {
	pub, ok := kr.PublicKey(b.Author)
	if !ok {
		return fmt.Errorf("block: unknown or revoked author %q", b.Author)
	}
	sig, err := base64.StdEncoding.DecodeString(b.Signature)
	if err != nil {
		return fmt.Errorf("block: bad signature encoding: %w", err)
	}
	if !ed25519.Verify(pub, blockCanonical(b), sig) {
		return fmt.Errorf("block: signature verification failed for author %q", b.Author)
	}
	return nil
}

// verifyBlockSigAllowRevoked checks a block's signature using the author's key
// even if that key has been revoked. Used ONLY for fraud-proof verification,
// which must survive revocation of the equivocator (VerifyBlock, used on the
// ingest path, deliberately rejects revoked authors).
func verifyBlockSigAllowRevoked(kr *TrustKeyring, b SignedBlock) error {
	pub, ok := kr.VerifyingKey(b.Author)
	if !ok {
		return fmt.Errorf("block: no key on record for author %q", b.Author)
	}
	sig, err := base64.StdEncoding.DecodeString(b.Signature)
	if err != nil {
		return fmt.Errorf("block: bad signature encoding: %w", err)
	}
	if !ed25519.Verify(pub, blockCanonical(b), sig) {
		return fmt.Errorf("block: signature verification failed for author %q", b.Author)
	}
	return nil
}

// CRDTObject extracts the plain CRDT object carried by a block (for merging into
// a CRDTStore once the block is accepted).
func (b SignedBlock) CRDTObject() CRDTObject {
	return CRDTObject{ID: b.ObjectID, Value: b.Value, Version: b.Version.Clone()}
}

// EquivocationProof is a self-verifying certificate that an author equivocated:
// two distinct, validly-signed blocks at the SAME (author, seq). Anyone can
// re-verify both signatures and observe Seq/Author match while BlockHash differs.
type EquivocationProof struct {
	Author string      `json:"author"`
	Seq    uint64      `json:"seq"`
	A      SignedBlock `json:"block_a"`
	B      SignedBlock `json:"block_b"`
}

// EquivocationDetector indexes accepted blocks by (author, seq) and flags any
// author that presents two different blocks at the same sequence position.
type EquivocationDetector struct {
	mu sync.RWMutex
	// seen[author][seq] = block hash first accepted at that position.
	seen map[string]map[uint64]string
	// store[author][seq] = the actual block (to build a fraud proof on conflict).
	store map[string]map[uint64]SignedBlock
	// equivocators are authors caught equivocating (excluded from convergence).
	equivocators map[string]EquivocationProof
}

// NewEquivocationDetector returns an empty detector.
func NewEquivocationDetector() *EquivocationDetector {
	return &EquivocationDetector{
		seen:         make(map[string]map[uint64]string),
		store:        make(map[string]map[uint64]SignedBlock),
		equivocators: make(map[string]EquivocationProof),
	}
}

// Observe records a (signature-valid) block and checks for equivocation. It
// returns (proof, true) when this block conflicts with a previously-seen block at
// the same (author, seq) — i.e. the author equivocated. A repeat of the SAME
// block is idempotent (no conflict). Callers should verify the signature with
// VerifyBlock before Observe; an unsigned/forged block is not the author's fault.
func (d *EquivocationDetector) Observe(b SignedBlock) (EquivocationProof, bool) {
	h := BlockHash(b)
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.seen[b.Author] == nil {
		d.seen[b.Author] = make(map[uint64]string)
		d.store[b.Author] = make(map[uint64]SignedBlock)
	}
	prevHash, ok := d.seen[b.Author][b.Seq]
	if !ok {
		d.seen[b.Author][b.Seq] = h
		d.store[b.Author][b.Seq] = b
		return EquivocationProof{}, false
	}
	if prevHash == h {
		return EquivocationProof{}, false // same block again — fine.
	}
	// Two different blocks at the same (author, seq): equivocation.
	proof := EquivocationProof{
		Author: b.Author,
		Seq:    b.Seq,
		A:      d.store[b.Author][b.Seq],
		B:      b,
	}
	d.equivocators[b.Author] = proof
	return proof, true
}

// IsEquivocator reports whether an author has been caught equivocating.
func (d *EquivocationDetector) IsEquivocator(author string) bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	_, bad := d.equivocators[author]
	return bad
}

// Proof returns the stored equivocation proof for an author, if any.
func (d *EquivocationDetector) Proof(author string) (EquivocationProof, bool) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	p, ok := d.equivocators[author]
	return p, ok
}

// BlockWriter produces a correctly-chained sequence of signed blocks for one
// local author: it tracks the author's monotonic seq and the running prev-hash so
// each new write links to the last. This is how an honest node authors CRDT
// writes as Blocklace blocks (one chain, no equivocation by construction).
type BlockWriter struct {
	mu       sync.Mutex
	author   string
	priv     ed25519.PrivateKey
	seq      uint64
	prevHash string
}

// NewBlockWriter creates a writer for the given author + private key.
func NewBlockWriter(author string, priv ed25519.PrivateKey) *BlockWriter {
	return &BlockWriter{author: author, priv: priv}
}

// Write authors the next block in this node's chain for an object write.
func (w *BlockWriter) Write(objectID, value string, version VersionVector) SignedBlock {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.seq++
	b := SignBlock(w.priv, w.author, w.seq, w.prevHash, objectID, value, version)
	w.prevHash = BlockHash(b)
	return b
}

// VerifyEquivocationProof independently re-checks a fraud certificate: both
// blocks must be validly signed by the SAME author at the SAME seq, and differ.
// This lets any node act on a proof relayed by another without trusting the
// relayer — the proof is self-verifying.
func VerifyEquivocationProof(kr *TrustKeyring, p EquivocationProof) error {
	if p.A.Author != p.Author || p.B.Author != p.Author {
		return fmt.Errorf("equivocation proof: author mismatch")
	}
	if p.A.Seq != p.Seq || p.B.Seq != p.Seq {
		return fmt.Errorf("equivocation proof: seq mismatch")
	}
	if BlockHash(p.A) == BlockHash(p.B) {
		return fmt.Errorf("equivocation proof: blocks are identical (no equivocation)")
	}
	// Use the revocation-tolerant verifier: a fraud proof must remain checkable
	// AFTER the equivocator is revoked (revocation is the consequence of the very
	// fraud this proof attests). The normal ingest path (VerifyBlock) still
	// rejects revoked authors so no new write from them is accepted.
	if err := verifyBlockSigAllowRevoked(kr, p.A); err != nil {
		return fmt.Errorf("equivocation proof: block A invalid: %w", err)
	}
	if err := verifyBlockSigAllowRevoked(kr, p.B); err != nil {
		return fmt.Errorf("equivocation proof: block B invalid: %w", err)
	}
	return nil
}
