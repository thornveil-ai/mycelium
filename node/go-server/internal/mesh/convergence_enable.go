// Package mesh — production wiring for the observable-convergence + attestation
// substrate. Before this, AttachConvergence / AttachAttestation existed but were
// called only in tests, so a running node returned the v1 membership-health
// metric and never exercised the CRDT / Menger / spectral / attestation path.
// EnableConvergenceSubstrate wires it all into a live node so /mesh/convergence
// reports the real crdt+menger metric and the trust layer is active.

package mesh

import (
	"context"
	"crypto/ed25519"
	"time"
)

// ConvergenceSubstrate is the live observable-convergence + trust bundle attached
// to a running node. Held by callers that need to author CRDT writes as blocks.
type ConvergenceSubstrate struct {
	Store        *CRDTStore
	Graph        *PeerGraph
	Keyring      *TrustKeyring
	Attestations *AttestationIndex
	Writer       *BlockWriter
	PubKey       ed25519.PublicKey
}

// EnableConvergenceSubstrate constructs and attaches the full convergence +
// attestation substrate to a live mesh, and starts a background loop that keeps
// the peer-edge graph in sync with the registry (self linked to each online
// peer) so Menger k and the spectral gap reflect the real live topology. The
// node generates its own ed25519 identity (in-memory; durable enrollment is the
// admission track) and registers its own public key in the keyring. Returns the
// substrate so the caller can author writes via Writer.
//
// Idempotent-safe to call once after mesh.New. The graph-sync loop stops with the
// mesh context.
func (m *Mesh) EnableConvergenceSubstrate(ctx context.Context) (*ConvergenceSubstrate, error) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		return nil, err
	}
	nodeID := m.config.NodeID
	sub := &ConvergenceSubstrate{
		Store:        NewCRDTStore(nodeID),
		Graph:        NewPeerGraph(),
		Keyring:      NewTrustKeyring(),
		Attestations: NewAttestationIndex(),
		Writer:       NewBlockWriter(nodeID, priv),
		PubKey:       pub,
	}
	// Register our own identity; peer keys are added at admission (the enrollment
	// track) so their blocks/attestations can be verified.
	sub.Keyring.Add(nodeID, pub, m.config.MeshID)
	sub.Graph.AddNode(nodeID)

	m.AttachConvergence(sub.Store, sub.Graph)
	m.AttachAttestation(sub.Keyring, sub.Attestations)

	go m.syncGraphLoop(ctx, sub.Graph)
	m.logger.Info("convergence substrate enabled",
		"node_id", nodeID, "metric", "crdt+menger")
	return sub, nil
}

// syncGraphLoop keeps the peer-edge graph aligned with the registry: this node is
// linked to each currently-online peer. This is the honest "sessions I hold"
// topology the convergence metric measures over. Peers that go offline are
// dropped; the graph re-densifies as they return.
func (m *Mesh) syncGraphLoop(ctx context.Context, _ *PeerGraph) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	self := m.config.NodeID
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			online := map[string]struct{}{}
			for _, p := range m.registry.List() {
				if p.IsOnline(m.config.PeerTimeout) {
					online[p.NodeID] = struct{}{}
				}
			}
			// Rebuild self's adjacency to match the live online set as a FRESH,
			// thereafter-immutable graph, and atomically swap the mesh's graph
			// pointer to it. Readers capture the pointer once (currentGraph) so the
			// graph they hold never mutates underneath them — race-free without
			// locking the graph contents. (single-node view: self <-> online peers)
			ng := NewPeerGraph()
			ng.AddNode(self)
			for id := range online {
				ng.AddEdge(self, id)
			}
			m.setGraph(ng)
		}
	}
}
