// Package mesh — reach-back execution (open + verify the disjoint tunnels).
//
// PlanReachBack computes WHICH k vertex-disjoint first-hops to use. By itself
// that is a recommendation — the SPOF is only actually removed once the node
// proves it can reach the target over those disjoint hops. This file does the
// execution half (#293): it dials each planned first-hop and reports how many are
// actually live, so "k disjoint mTLS paths" is a VERIFIED runtime number, not an
// aspirational plan.
//
// Honest scope: this verifies REACHABILITY of the k disjoint first-hops (each hop
// answers over the mesh's HTTP/mTLS client). It does not yet pin a long-lived
// multiplexed session per path — that is transport-layer work — but it removes
// the "nothing actually checks the paths are dialable" gap: an OpenReachBack
// result with VerifiedK>=floor means the node has, right now, k independently
// reachable disjoint entry points to the target.

package mesh

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// ReachBackStatus is the result of attempting to open a reach-back plan: the plan
// plus which first-hops were actually reachable (verified live).
type ReachBackStatus struct {
	Plan ReachBackPlan `json:"plan"`
	// LiveFirstHops are the planned first-hops that answered a probe just now.
	LiveFirstHops []string `json:"live_first_hops"`
	// VerifiedK is len(LiveFirstHops): the number of disjoint entry points proven
	// reachable at this moment. This is the honest, runtime survivability number.
	VerifiedK int `json:"verified_k"`
	// Survivable is true when VerifiedK >= Floor AND (when assessable) the trust
	// floor holds — i.e. the SPOF is actually removed, not just planned away.
	Survivable bool `json:"survivable"`
}

// OpenReachBack computes the plan for target and probes each planned first-hop to
// verify it is actually reachable, returning a ReachBackStatus. Probes run
// concurrently with a short per-hop timeout over the mesh's HTTP/mTLS client.
func (m *Mesh) OpenReachBack(ctx context.Context, target string) ReachBackStatus {
	plan := m.PlanReachBack(target)
	st := ReachBackStatus{Plan: plan}
	if len(plan.FirstHops) == 0 {
		return st
	}

	client := &http.Client{Timeout: 3 * time.Second}
	if m.forwarder != nil && m.forwarder.client != nil {
		client = m.forwarder.client // reuse configured mTLS/pinned client
	}

	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, hop := range plan.FirstHops {
		peer := m.registry.Get(hop)
		if peer == nil {
			continue
		}
		wg.Add(1)
		go func(id, addr string) {
			defer wg.Done()
			if probeReachable(ctx, client, addr) {
				mu.Lock()
				st.LiveFirstHops = append(st.LiveFirstHops, id)
				mu.Unlock()
			}
		}(peer.NodeID, peer.Address)
	}
	wg.Wait()

	st.VerifiedK = len(st.LiveFirstHops)
	trustOK := plan.TrustDiverseK < 0 || plan.TrustFloorSatisfied // -1 = not assessable
	st.Survivable = st.VerifiedK >= plan.Floor && trustOK
	return st
}

// probeReachable does a lightweight GET /health against a peer address and
// reports whether it answered (any HTTP status = reachable; transport error =
// not). Honest liveness, not a deep check.
func probeReachable(ctx context.Context, client *http.Client, address string) bool {
	if address == "" {
		return false
	}
	url := fmt.Sprintf("%s%s/health", peerScheme(address), address)
	pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(pctx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return true
}

// handleReachBackOpen serves a live reach-back attempt (plan + verified tunnels).
//
// GET /mesh/reachback/open?target=<node-id>
func (m *Mesh) handleReachBackOpen(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, m.OpenReachBack(r.Context(), r.URL.Query().Get("target")))
}
