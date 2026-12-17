// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package assurance is the Mycelium-side adapter that lets the standalone Basidium
// trust layer (github.com/thornveil-ai/basidium) ride on top of this mesh. It
// implements Basidium's two ports — Attestor and Bus — over real mesh primitives:
//
//   - MeshAttestor uses the mesh TrustKeyring: a report is attested iff its source
//     is an enrolled, non-revoked identity. Mesh enrollment is the Sybil/admission
//     gate; Revoke evicts a compromised identity, after which its reports no longer
//     count toward trust.
//   - MeshBus stores each report as a CRDT object, so report storage and
//     convergence ride the mesh's CRDT layer.
//
// Basidium stays net-agnostic — it never imports the mesh; this adapter (and the
// dependency direction) lives here, in Mycelium, the test mesh net.
package assurance

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/jeranaias/mycelium/internal/mesh"
	"github.com/thornveil-ai/basidium/trust"
)

// ContentHash is the canonical hash of a report's asserted value — the quantity an
// attestation binds to, so a valid signature can't be moved onto a different value.
func ContentHash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// MeshAttestor implements basidium ports.Attestor over the mesh trust root with
// PER-MESSAGE cryptographic verification: each report carries a serialized
// mesh.HolderAttestation (ed25519 over node|object|contentHash|nonce|validity),
// verified against the enrolled, non-revoked key. Identity-presence alone is NOT
// enough — the exact report must be signed by the claimed source.
type MeshAttestor struct{ KR *mesh.TrustKeyring }

// Verify returns true iff the report carries a valid attestation that (1) is signed
// by an enrolled, non-revoked key, (2) binds to THIS report's source and object, and
// (3) matches THIS report's value (content hash). Unsigned, forged, tampered,
// cross-bound, expired, or revoked-signer reports all fail.
func (a *MeshAttestor) Verify(r trust.Report) bool {
	if a == nil || a.KR == nil || len(r.Attestation) == 0 {
		return false // no provenance material -> not attested
	}
	var att mesh.HolderAttestation
	if err := json.Unmarshal(r.Attestation, &att); err != nil {
		return false
	}
	// Bind to this report: a valid attestation for one (source,object) cannot be
	// lifted onto another source or object.
	if att.NodeID != r.SourceID || att.ObjectID != r.ObjectID {
		return false
	}
	// Bind to this value: signature must cover the exact content hash.
	return mesh.VerifyHolderAttestation(a.KR, att, ContentHash(r.Value)) == nil
}

// MeshBus implements basidium ports.Bus over the mesh CRDT store.
type MeshBus struct {
	store *mesh.CRDTStore
	mu    sync.Mutex
	seq   int
	index map[string][]string // objectID -> CRDT keys (storage is per-report)
}

// NewMeshBus wraps a mesh CRDT store as a Basidium report bus.
func NewMeshBus(store *mesh.CRDTStore) *MeshBus {
	return &MeshBus{store: store, index: map[string][]string{}}
}

// Publish stores the report as a CRDT object (unique key per publish, so
// re-evaluation never re-ingests and a source can carry distinct values).
func (b *MeshBus) Publish(r trust.Report) error {
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	b.mu.Lock()
	key := fmt.Sprintf("%s|%s|%d", r.ObjectID, r.SourceID, b.seq)
	b.seq++
	b.index[r.ObjectID] = append(b.index[r.ObjectID], key)
	b.mu.Unlock()
	b.store.Put(key, string(raw))
	return nil
}

// Reports returns every stored report for an object, read back through the CRDT store.
func (b *MeshBus) Reports(objectID string) ([]trust.Report, error) {
	b.mu.Lock()
	keys := append([]string(nil), b.index[objectID]...)
	b.mu.Unlock()
	out := make([]trust.Report, 0, len(keys))
	for _, k := range keys {
		obj, ok := b.store.Get(k)
		if !ok {
			continue
		}
		var r trust.Report
		if err := json.Unmarshal([]byte(obj.Value), &r); err != nil {
			continue
		}
		out = append(out, r)
	}
	return out, nil
}
