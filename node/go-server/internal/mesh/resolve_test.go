package mesh

import (
	"testing"
	"time"
)

func TestResolve_LocalObjectIsZeroHop(t *testing.T) {
	m := buildMeshForTest(t, "self")
	store := NewCRDTStore("self")
	store.Put("mission-42", "objective: hold the bridge")
	m.AttachConvergence(store, nil)

	r := m.Resolve("mission-42")
	if r.Kind != ResolveObject || r.Hops != 0 || !r.Local {
		t.Fatalf("local object must resolve 0-hop local, got kind=%s hops=%d local=%v", r.Kind, r.Hops, r.Local)
	}
	if len(r.Path) != 1 || r.Path[0] != "self" {
		t.Fatalf("0-hop path must be [self], got %v", r.Path)
	}
}

func TestResolve_RemoteObjectIsOneHopToNearestHolder(t *testing.T) {
	m := buildMeshForTest(t, "self")
	// Two live holders with different load; resolver must pick the less-loaded.
	near := &Peer{NodeID: "near", Address: "near:8787", LastSeen: time.Now(), Load: 0.1}
	far := &Peer{NodeID: "far", Address: "far:8787", LastSeen: time.Now(), Load: 0.9}
	m.registry.Register(near)
	m.registry.Register(far)

	store := NewCRDTStore("self")
	m.AttachConvergence(store, nil)
	// Both peers reported holding the object; local store does NOT have it.
	store.RecordPeerSnapshot("near", []CRDTObject{{ID: "intel-7"}})
	store.RecordPeerSnapshot("far", []CRDTObject{{ID: "intel-7"}})

	r := m.Resolve("intel-7")
	if r.Kind != ResolveObject || r.Hops != 1 {
		t.Fatalf("remote object must be 1-hop object, got kind=%s hops=%d", r.Kind, r.Hops)
	}
	if r.Holder != "near" {
		t.Fatalf("must pick least-loaded holder 'near', got %q (holders=%v)", r.Holder, r.Holders)
	}
	if len(r.Path) != 2 || r.Path[1] != "near" {
		t.Fatalf("1-hop path must be [self, near], got %v", r.Path)
	}
	if r.HolderAddress != "near:8787" {
		t.Fatalf("holder address must be resolved for the forwarder, got %q", r.HolderAddress)
	}
}

func TestResolve_ServiceServedByPeerIsOneHop(t *testing.T) {
	m := buildMeshForTest(t, "self")
	m.registry.Register(&Peer{NodeID: "gpu1", Address: "gpu1:8787", Model: "gemma-4-26b", LastSeen: time.Now()})

	r := m.Resolve("gemma-4-26b")
	if r.Kind != ResolveService || r.Hops != 1 || r.Holder != "gpu1" {
		t.Fatalf("service on a peer must be 1-hop to that peer, got kind=%s hops=%d holder=%q", r.Kind, r.Hops, r.Holder)
	}
}

func TestResolve_LocalServiceIsZeroHop(t *testing.T) {
	m := buildMeshForTest(t, "self")
	m.config.Model = "local-gemma"
	r := m.Resolve("local-gemma")
	if r.Kind != ResolveService || r.Hops != 0 || !r.Local {
		t.Fatalf("self-served model must be 0-hop local, got kind=%s hops=%d local=%v", r.Kind, r.Hops, r.Local)
	}
}

func TestResolve_UnknownIsUnresolved(t *testing.T) {
	m := buildMeshForTest(t, "self")
	m.AttachConvergence(NewCRDTStore("self"), nil)
	r := m.Resolve("does-not-exist")
	if r.Kind != ResolveNone || r.Hops != -1 {
		t.Fatalf("unknown name must be unresolved (-1), got kind=%s hops=%d", r.Kind, r.Hops)
	}
}

func TestResolve_HolderForgottenOnLeave(t *testing.T) {
	store := NewCRDTStore("self")
	store.RecordPeerSnapshot("p1", []CRDTObject{{ID: "o1"}})
	if h := store.Holders("o1"); len(h) != 1 || h[0] != "p1" {
		t.Fatalf("p1 should hold o1, got %v", h)
	}
	store.ForgetPeer("p1")
	if h := store.Holders("o1"); len(h) != 0 {
		t.Fatalf("after ForgetPeer, o1 must have no holders, got %v", h)
	}
}
