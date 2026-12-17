// Package mesh — CRDT anti-entropy (real peer state exchange).
//
// Until now the convergence metric measured local divergence against an ASSUMED
// state (an empty peer replica), because nodes never actually exchanged CRDT
// state. This file is the real thing: a push-pull anti-entropy round where a node
// sends its CRDT snapshot to each topology neighbor, the neighbor merges it and
// returns its own snapshot, and both sides record what the other holds. After a
// round, crdtDivergenceEnergy() compares against REAL reported peer state, so
// "energy drains to 0" means the mesh was OBSERVED to agree — not assumed.
//
// Transport is abstracted behind aeTransport so the production node uses real
// HTTP (POST /mesh/gossip/crdt-snapshot) while the in-process measurement harness
// (cmd/mesh-converge) drives the exact same round logic over direct calls with
// injected latency/loss — giving honest "measured convergence (emulated network)"
// numbers without standing up sockets for 1024 nodes.

package mesh

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// defaultAntiEntropyInterval is how often a live node runs an anti-entropy round
// in production. One round = one push-pull with every live topology neighbor.
const defaultAntiEntropyInterval = 5 * time.Second

// SnapshotExchanger exchanges a CRDT snapshot with a peer and returns the peer's
// snapshot (push-pull). The production implementation is HTTP; the in-process
// measurement harness (cmd/mesh-converge) supplies a direct implementation so it
// can drive the exact same round logic without sockets. Exported so external
// drivers (the harness) can implement and pass it to RunAntiEntropyRound.
type SnapshotExchanger interface {
	Exchange(ctx context.Context, peer *Peer, fromNodeID string, local []CRDTObject) ([]CRDTObject, error)
}

// ReceiveSnapshot merges an incoming peer snapshot into the local store and
// records the peer's reported replica (for per-peer divergence + holder lookup).
// Called by the HTTP handler and directly by the in-process harness transport.
//
// VERIFY-ON-FETCH: when an attestation index is attached and the sending peer has
// a verified attestation for an incoming object, the object's content hash is
// recomputed and checked against the attested hash. An object that contradicts
// what its holder cryptographically committed to is REJECTED (not merged) — this
// is the real fetch-time check, not just signature-checking a claim. Returns the
// rejected object IDs (empty when all content verified or unattested).
func (m *Mesh) ReceiveSnapshot(fromNodeID string, snap []CRDTObject) []string {
	if m.crdt == nil {
		return nil
	}
	var rejected []string
	accepted := make([]CRDTObject, 0, len(snap))
	for _, o := range snap {
		if m.attIndex != nil {
			if err := m.attIndex.VerifyFetchedObject(fromNodeID, o); err != nil {
				rejected = append(rejected, o.ID)
				continue // do NOT merge content that contradicts its attestation
			}
		}
		m.crdt.MergeRemote(o)
		accepted = append(accepted, o)
	}
	// Record only the accepted (content-verified or unattested) objects as the
	// peer's holdings, so a lying holder isn't credited with the bad object.
	m.crdt.RecordPeerSnapshot(fromNodeID, accepted)
	return rejected
}

// antiEntropyNeighbors returns the live peers this node should gossip with this
// round. When a topology graph is attached, it is exactly the node's live graph
// neighbors (so convergence is measured over the real overlay, not an arbitrary
// fan-out). Otherwise it falls back to all live registry peers.
func (m *Mesh) antiEntropyNeighbors() []*Peer {
	live := make(map[string]*Peer)
	for _, p := range m.registry.List() {
		if p.IsOnline(m.config.PeerTimeout) {
			live[p.NodeID] = p
		}
	}
	if graph := m.currentGraph(); graph != nil {
		var out []*Peer
		for _, nb := range graph.Neighbors(m.config.NodeID) {
			if p, ok := live[nb]; ok {
				out = append(out, p)
			}
		}
		return out
	}
	out := make([]*Peer, 0, len(live))
	for _, p := range live {
		out = append(out, p)
	}
	return out
}

// RunAntiEntropyRound runs one push-pull round: for each live neighbor, send our
// snapshot, merge the snapshot they return, and record their reported state.
// Pure of side effects beyond CRDT merges; safe to call on a ticker or from the
// measurement harness. Returns the number of peers successfully exchanged with.
func (m *Mesh) RunAntiEntropyRound(ctx context.Context, tr SnapshotExchanger) int {
	if m.crdt == nil {
		return 0
	}
	local := m.crdt.Snapshot()
	exchanged := 0
	for _, peer := range m.antiEntropyNeighbors() {
		remote, err := tr.Exchange(ctx, peer, m.config.NodeID, local)
		if err != nil {
			continue
		}
		m.ReceiveSnapshot(peer.NodeID, remote)
		exchanged++
	}
	return exchanged
}

// startAntiEntropy launches the production anti-entropy loop (HTTP transport).
// No-op when no CRDT store is attached. Stops on ctx cancellation.
func (m *Mesh) startAntiEntropy(ctx context.Context) {
	if m.crdt == nil {
		return
	}
	tr := &httpSnapshotTransport{client: &http.Client{Timeout: 10 * time.Second}}
	go func() {
		ticker := time.NewTicker(defaultAntiEntropyInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				m.RunAntiEntropyRound(ctx, tr)
			}
		}
	}()
}

// ---- HTTP transport + handler ---------------------------------------------

// httpSnapshotTransport POSTs the local snapshot to a peer's
// /mesh/gossip/crdt-snapshot and reads back the peer's snapshot (push-pull).
type httpSnapshotTransport struct{ client *http.Client }

func (t *httpSnapshotTransport) Exchange(ctx context.Context, peer *Peer, fromNodeID string, local []CRDTObject) ([]CRDTObject, error) {
	body, err := json.Marshal(local)
	if err != nil {
		return nil, err
	}
	url := fmt.Sprintf("%s%s/mesh/gossip/crdt-snapshot", peerScheme(peer.Address), peer.Address)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Mycelium-From", fromNodeID)
	resp, err := t.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("anti-entropy: peer %s returned %d", peer.NodeID, resp.StatusCode)
	}
	var remote []CRDTObject
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&remote); err != nil {
		return nil, err
	}
	return remote, nil
}

// handleCRDTSnapshot is the receiving half of push-pull anti-entropy: merge the
// sender's snapshot, record it, and return our own snapshot so the sender can
// merge ours. GET is rejected; this is POST-only.
//
// POST /mesh/gossip/crdt-snapshot
func (m *Mesh) handleCRDTSnapshot(w http.ResponseWriter, r *http.Request) {
	if m.crdt == nil {
		http.Error(w, "crdt not enabled", http.StatusServiceUnavailable)
		return
	}
	from := r.Header.Get("X-Mycelium-From")
	var incoming []CRDTObject
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<20)).Decode(&incoming); err != nil {
		http.Error(w, "bad snapshot", http.StatusBadRequest)
		return
	}
	m.ReceiveSnapshot(from, incoming)
	writeJSON(w, http.StatusOK, m.crdt.Snapshot())
}
