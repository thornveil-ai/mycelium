// Package mesh — semantic name resolution (the "one hop to any piece of the pie").
//
// THE CLAIM, MADE DEFENSIBLE:
//   Operators want to address WHAT they need — an object ID, a service, a model —
//   not WHERE it lives (an IP:port). And they want it in "one hop." Taken
//   literally ("every node directly linked to every other") that is a full mesh,
//   O(N²) links, and contradicts the log-N expander the rest of the design uses.
//   So this resolver implements the HONEST version of the claim, distinguishing
//   two operations that are easy to conflate:
//
//     * SPREADING new truth (gossip/anti-entropy) costs log N hops — the
//       scaling-correct expander path. You never block a read on it.
//     * READING converged truth is 0–1 hop:
//         0-hop  the local CRDT replica already holds it (convergence pushed the
//                pie to your table); read it locally, no network at all.
//         1-hop  a known holder peer serves it via a single relay (the overlay
//                resolves the name to that peer; the DHT/forwarder do the relay).
//
//   So "one hop to any piece of the pie" = a semantic-addressing layer over
//   CRDT-replicated state where the common case is a local read and the worst
//   case is one relayed lookup. That is what this file delivers.

package mesh

import "net/http"

// ResolutionKind classifies what a name resolved to.
type ResolutionKind string

const (
	ResolveObject  ResolutionKind = "object"  // a replicated CRDT object
	ResolveService ResolutionKind = "service" // a model / service name a peer serves
	ResolveNone    ResolutionKind = "none"    // unresolved
)

// Resolution is the answer to "where is <name>, and how far?".
type Resolution struct {
	Name string         `json:"name"`
	Kind ResolutionKind `json:"kind"`
	// Hops: 0 = local replica (zero network), 1 = single relay to a holder,
	// -1 = unresolved (no local replica, no known holder, no serving peer).
	Hops int `json:"hops"`
	// Local is true for a 0-hop hit (the converged truth is already here).
	Local bool `json:"local"`
	// Verified is true when the chosen holder presented a cryptographically valid,
	// unexpired HolderAttestation for this object. It means "this holder committed
	// to specific content under its key" — and the content is then checked at
	// fetch time by ReceiveSnapshot.VerifyFetchedObject (an object whose bytes
	// contradict the attested hash is rejected, not merged). False means the
	// holder is an unverified hint, advisory only. Local hits are inherently
	// verified (the data is ours). A liar with no valid attestation is never
	// Verified, and a liar that attests one hash but serves different bytes is
	// caught on fetch.
	Verified bool `json:"verified"`
	// Holder is the chosen peer for a 1-hop resolution (nearest by latency,
	// among live holders); empty for local or unresolved.
	Holder string `json:"holder,omitempty"`
	// Holders lists all peers known to hold/serve the name (diagnostics).
	Holders []string `json:"holders,omitempty"`
	// Path is the resolved route: [self] for local, [self, holder] for 1-hop.
	Path []string `json:"path,omitempty"`
	// HolderAddress is the reachable endpoint of Holder (for the forwarder).
	HolderAddress string `json:"holder_address,omitempty"`
}

// Resolve maps a name (object ID or service/model name) to its nearest replica
// or holder, preferring a 0-hop local read, then a 1-hop relay. Pure read of
// current mesh state.
func (m *Mesh) Resolve(name string) Resolution {
	self := m.config.NodeID
	res := Resolution{Name: name, Kind: ResolveNone, Hops: -1}
	if name == "" {
		return res
	}

	// 1) 0-hop: the local CRDT replica already holds this object. Convergence
	//    pre-positioned the truth here; no network needed. A local read is
	//    inherently verified — the data is ours.
	if m.crdt != nil && m.crdt.Has(name) {
		res.Kind = ResolveObject
		res.Hops = 0
		res.Local = true
		res.Verified = true
		res.Path = []string{self}
		return res
	}

	// 2) 1-hop (object): a peer reported holding this object. Prefer holders that
	//    presented a VERIFIED attestation (verify-on-fetch); fall back to
	//    unverified hints but mark them Verified=false so callers know to prove
	//    on fetch. A Byzantine liar with no valid attestation is never Verified.
	if m.crdt != nil {
		verified := []string(nil)
		if m.attIndex != nil {
			verified = m.attIndex.VerifiedHolders(name)
		}
		hint := m.crdt.Holders(name)
		if len(verified) > 0 || len(hint) > 0 {
			res.Kind = ResolveObject
			if len(verified) > 0 {
				res.Holders = verified
				if best := m.nearestLivePeer(verified); best != nil {
					res.Hops = 1
					res.Verified = true
					res.Holder = best.NodeID
					res.HolderAddress = best.Address
					res.Path = []string{self, best.NodeID}
				}
			} else {
				// Only unverified hints exist: return as advisory, not Verified.
				res.Holders = hint
				if best := m.nearestLivePeer(hint); best != nil {
					res.Hops = 1
					res.Verified = false
					res.Holder = best.NodeID
					res.HolderAddress = best.Address
					res.Path = []string{self, best.NodeID}
				}
			}
			return res
		}
	}

	// 3) 0-hop (service): this node itself serves the requested model/service.
	if m.config.Model != "" && m.config.Model == name {
		res.Kind = ResolveService
		res.Hops = 0
		res.Local = true
		res.Path = []string{self}
		return res
	}

	// 4) 1-hop (service): a peer serves this model/service name. Pick the best
	//    live one.
	var serving []*Peer
	for _, p := range m.registry.List() {
		if p.Model == name && p.IsOnline(m.config.PeerTimeout) {
			serving = append(serving, p)
		}
	}
	if len(serving) > 0 {
		res.Kind = ResolveService
		for _, p := range serving {
			res.Holders = append(res.Holders, p.NodeID)
		}
		if best := bestPeer(serving); best != nil {
			res.Hops = 1
			res.Holder = best.NodeID
			res.HolderAddress = best.Address
			res.Path = []string{self, best.NodeID}
		}
		return res
	}

	return res // unresolved
}

// nearestLivePeer returns the best live peer among the given node IDs, or nil if
// none are live/known. "Best" = lowest load, then highest reputation/throughput
// (Peer carries no direct latency measurement; load is the live-cost proxy).
func (m *Mesh) nearestLivePeer(ids []string) *Peer {
	var live []*Peer
	for _, id := range ids {
		p := m.registry.Get(id)
		if p == nil || !p.IsOnline(m.config.PeerTimeout) {
			continue
		}
		live = append(live, p)
	}
	return bestPeer(live)
}

// bestPeer picks the lowest-load peer, breaking ties by higher reputation then
// higher throughput. Returns nil for an empty set. Deterministic given inputs.
func bestPeer(peers []*Peer) *Peer {
	var best *Peer
	for _, p := range peers {
		if best == nil || betterPeer(p, best) {
			best = p
		}
	}
	return best
}

// betterPeer reports whether a is preferable to b: less loaded first, then more
// reputable, then faster.
func betterPeer(a, b *Peer) bool {
	if a.Load != b.Load {
		return a.Load < b.Load
	}
	if a.Reputation != b.Reputation {
		return a.Reputation > b.Reputation
	}
	return a.ThroughputTPS > b.ThroughputTPS
}

// handleResolve serves a semantic name resolution.
//
// GET /mesh/resolve?name=<object-id-or-service>
func (m *Mesh) handleResolve(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, m.Resolve(r.URL.Query().Get("name")))
}
