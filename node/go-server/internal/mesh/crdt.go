// Package mesh — CRDT state layer (B1).
//
// This file provides the real conflict-free replicated state substrate that the
// convergence layer measures. v1 of the convergence metric (convergence.go)
// derived divergence energy from membership/health only, because the mesh had
// no general per-object replicated state to observe. This adds that state:
//
//   - Each replicated mission object carries a VERSION VECTOR: a map from
//     replica (node) ID to a monotonically increasing counter.
//   - The merge operation is a per-key max, which is associative, commutative,
//     and idempotent — i.e. a join-semilattice (Shapiro et al. 2011; the
//     delta-state formulation of Almeida et al. 2018).
//   - TRUE divergence energy between two replicas of an object is the L1
//     distance of their version vectors; across the store and all known peers
//     it is the quantity convergence.go always wanted to compute.
//
// This is intentionally a clean, dependency-free core: the object payloads are
// opaque (a CRDT register value + its version vector). Wiring it into the live
// gossip/anti-entropy path is B-phase follow-on; this layer is unit-testable in
// isolation and is what SnapshotFromStore (below) reads.

package mesh

import (
	"sort"
	"sync"
)

// VersionVector maps replica (node) ID -> event counter for one object.
// The zero value (nil) is a valid empty vector.
type VersionVector map[string]uint64

// Clone returns a deep copy so callers can mutate without aliasing.
func (vv VersionVector) Clone() VersionVector {
	if vv == nil {
		return VersionVector{}
	}
	out := make(VersionVector, len(vv))
	for k, v := range vv {
		out[k] = v
	}
	return out
}

// Merge returns the join (component-wise max) of two version vectors. This is
// the semilattice ⊔: associative, commutative, idempotent.
func (vv VersionVector) Merge(other VersionVector) VersionVector {
	out := vv.Clone()
	for k, v := range other {
		if cur, ok := out[k]; !ok || v > cur {
			out[k] = v
		}
	}
	return out
}

// L1 returns the L1 distance between two version vectors over the union of
// their keys. This is the per-object divergence energy between two replicas:
// 0 iff the vectors are identical (the replicas have seen the same events).
func (vv VersionVector) L1(other VersionVector) float64 {
	seen := make(map[string]struct{}, len(vv)+len(other))
	for k := range vv {
		seen[k] = struct{}{}
	}
	for k := range other {
		seen[k] = struct{}{}
	}
	var d float64
	for k := range seen {
		a := vv[k]
		b := other[k]
		if a > b {
			d += float64(a - b)
		} else {
			d += float64(b - a)
		}
	}
	return d
}

// Equal reports whether two version vectors are identical over their union.
func (vv VersionVector) Equal(other VersionVector) bool {
	return vv.L1(other) == 0
}

// CRDTObject is a single replicated object: an opaque last-writer value plus
// the version vector that orders its updates. Only the version vector
// participates in convergence measurement; Value is the payload the mesh
// disseminates (chat turn, mission marker, memory record, etc.).
type CRDTObject struct {
	ID      string        `json:"id"`
	Value   string        `json:"value"`
	Version VersionVector `json:"version"`
}

// Merge folds another replica of the same object into this one. Value follows
// the dominant version vector; on concurrent (incomparable) updates we take the
// lexicographically larger Value as a deterministic, convergent tie-break
// (a simple register CRDT). Returns the merged object; receiver unchanged.
func (o CRDTObject) Merge(other CRDTObject) CRDTObject {
	merged := CRDTObject{
		ID:      o.ID,
		Version: o.Version.Merge(other.Version),
	}
	switch {
	case dominates(other.Version, o.Version):
		merged.Value = other.Value
	case dominates(o.Version, other.Version):
		merged.Value = o.Value
	default: // concurrent: deterministic tie-break
		if other.Value > o.Value {
			merged.Value = other.Value
		} else {
			merged.Value = o.Value
		}
	}
	return merged
}

// dominates reports whether a >= b in every component (a happened-after-or-equal
// b in the version-vector partial order).
func dominates(a, b VersionVector) bool {
	for k, bv := range b {
		if a[k] < bv {
			return false
		}
	}
	return true
}

// CRDTStore is a thread-safe set of replicated objects on a single node. It is
// the local replica; remote replicas are observed via PeerSnapshot during
// anti-entropy and compared by ObjectDivergence.
type CRDTStore struct {
	mu      sync.RWMutex
	nodeID  string
	objects map[string]CRDTObject
	// peerObjects records, per peer, the set of object IDs that peer last
	// reported holding (via RecordPeerSnapshot during anti-entropy). It is the
	// "who holds the pie" index the semantic resolver uses to find a 1-hop
	// holder when the object is not in the local replica.
	peerObjects map[string]map[string]struct{}
	// peerSnaps records, per peer, the FULL last-reported replica (objects +
	// version vectors), so divergence energy is measured against each peer's
	// real state rather than an assumed-empty replica. Populated by
	// RecordPeerSnapshot during anti-entropy.
	peerSnaps map[string][]CRDTObject
}

// NewCRDTStore creates an empty store owned by nodeID.
func NewCRDTStore(nodeID string) *CRDTStore {
	return &CRDTStore{
		nodeID:      nodeID,
		objects:     make(map[string]CRDTObject),
		peerObjects: make(map[string]map[string]struct{}),
		peerSnaps:   make(map[string][]CRDTObject),
	}
}

// Has reports whether the local replica holds object id (a true 0-hop read).
func (s *CRDTStore) Has(id string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.objects[id]
	return ok
}

// RecordPeerSnapshot updates the per-peer holder index from an anti-entropy
// report: peerID now known to hold exactly the object IDs in snap. Replaces any
// prior record for that peer (a peer's snapshot is authoritative for its own
// replica contents at that moment).
func (s *CRDTStore) RecordPeerSnapshot(peerID string, snap []CRDTObject) {
	set := make(map[string]struct{}, len(snap))
	for _, o := range snap {
		set[o.ID] = struct{}{}
	}
	// Deep-copy version vectors so a later mutation of the caller's slice can't
	// alias our recorded peer state.
	stored := make([]CRDTObject, len(snap))
	for i, o := range snap {
		stored[i] = CRDTObject{ID: o.ID, Value: o.Value, Version: o.Version.Clone()}
	}
	s.mu.Lock()
	s.peerObjects[peerID] = set
	s.peerSnaps[peerID] = stored
	s.mu.Unlock()
}

// ForgetPeer drops a peer from the holder index (e.g. when it leaves the mesh).
func (s *CRDTStore) ForgetPeer(peerID string) {
	s.mu.Lock()
	delete(s.peerObjects, peerID)
	delete(s.peerSnaps, peerID)
	s.mu.Unlock()
}

// PeerDivergence returns the L1 version-vector divergence between this node's
// store and a specific peer's LAST-REPORTED replica. If the peer has never
// reported a snapshot, it is treated as an empty replica (the full magnitude of
// the local store) — so un-propagated writes register as energy until that peer
// actually reports having merged them. This is the real per-peer term the
// convergence metric sums over live peers.
func (s *CRDTStore) PeerDivergence(peerID string) float64 {
	s.mu.RLock()
	snap, ok := s.peerSnaps[peerID]
	s.mu.RUnlock()
	if !ok {
		return s.ObjectDivergence(nil)
	}
	return s.ObjectDivergence(snap)
}

// Holders returns the peer IDs last known to hold object id, sorted for
// determinism. Empty when no peer has reported holding it (the resolver then
// falls back to service/relay resolution).
func (s *CRDTStore) Holders(id string) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []string
	for peer, set := range s.peerObjects {
		if _, ok := set[id]; ok {
			out = append(out, peer)
		}
	}
	sort.Strings(out)
	return out
}

// Put performs a local write to object id, bumping this node's counter. This is
// the only operation that increments the local replica's version component.
func (s *CRDTStore) Put(id, value string) CRDTObject {
	s.mu.Lock()
	defer s.mu.Unlock()
	obj, ok := s.objects[id]
	if !ok {
		obj = CRDTObject{ID: id, Version: VersionVector{}}
	}
	obj.Version = obj.Version.Clone()
	obj.Version[s.nodeID]++
	obj.Value = value
	s.objects[id] = obj
	return obj
}

// MergeRemote folds a remote replica of an object into the local store.
func (s *CRDTStore) MergeRemote(remote CRDTObject) CRDTObject {
	s.mu.Lock()
	defer s.mu.Unlock()
	local, ok := s.objects[remote.ID]
	if !ok {
		s.objects[remote.ID] = remote
		return remote
	}
	merged := local.Merge(remote)
	s.objects[remote.ID] = merged
	return merged
}

// Get returns a copy of object id and whether it exists.
func (s *CRDTStore) Get(id string) (CRDTObject, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	o, ok := s.objects[id]
	if !ok {
		return CRDTObject{}, false
	}
	return CRDTObject{ID: o.ID, Value: o.Value, Version: o.Version.Clone()}, true
}

// Snapshot returns a stable, sorted copy of all objects — the form a node would
// hand a peer during anti-entropy.
func (s *CRDTStore) Snapshot() []CRDTObject {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]CRDTObject, 0, len(s.objects))
	for _, o := range s.objects {
		out = append(out, CRDTObject{ID: o.ID, Value: o.Value, Version: o.Version.Clone()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Len returns the number of objects in the store.
func (s *CRDTStore) Len() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.objects)
}

// ObjectDivergence returns the total L1 version-vector distance between this
// store and a peer's snapshot, summed over the union of object IDs. This is the
// TRUE (CRDT) divergence energy contribution from one peer:
//
//	0  iff  this node and the peer hold version-identical replicas of every
//	        object either of them knows about (fully converged w.r.t. that peer).
//
// A missing object on one side counts as distance against an empty vector,
// i.e. the full magnitude of the side that has it — so an un-propagated write
// shows up as energy until it reaches the peer.
func (s *CRDTStore) ObjectDivergence(peer []CRDTObject) float64 {
	s.mu.RLock()
	local := make(map[string]VersionVector, len(s.objects))
	for id, o := range s.objects {
		local[id] = o.Version
	}
	s.mu.RUnlock()

	remote := make(map[string]VersionVector, len(peer))
	for _, o := range peer {
		remote[o.ID] = o.Version
	}

	ids := make(map[string]struct{}, len(local)+len(remote))
	for id := range local {
		ids[id] = struct{}{}
	}
	for id := range remote {
		ids[id] = struct{}{}
	}

	var e float64
	for id := range ids {
		e += local[id].L1(remote[id])
	}
	return e
}
