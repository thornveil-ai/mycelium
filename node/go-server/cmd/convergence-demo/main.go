// convergence-demo — a self-contained, watchable simulation of the Mycelium
// observable-convergence layer.
//
// It holds a synthetic set of mesh peers, drives them through a realistic
// failure/heal cycle (settle -> single-node partition -> heal -> double
// partition below the connectivity floor -> heal), and serves:
//
//	GET /                        a live gauge UI (open in a browser)
//	GET /mesh/convergence        one-shot JSON snapshot
//	GET /mesh/convergence/stream SSE stream (~2 Hz) used by the gauge
//	POST /sim/partition          manually drop one live peer
//	POST /sim/heal               manually restore all peers
//	POST /sim/auto?on=true|false toggle the automatic cycle
//
// The metric and snapshot are the EXACT same code the production mesh serves
// (mesh.SnapshotFromPeers); only the peer set is synthetic. This is the
// "watch it converge" demo: the dial spikes on partition and drains to zero,
// and flags degraded (honestly) when connectivity drops below the floor.
//
// Run:  go run ./cmd/convergence-demo   (then open http://localhost:8799)
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/jeranaias/mycelium/internal/mesh"
)

const (
	peerTimeout    = 6 * time.Second
	healthInterval = 1 * time.Second
	floor          = 3 // tetrahedral connectivity floor (k>=3)
)

type sim struct {
	mu     sync.Mutex
	nodeID string
	peers  []*mesh.Peer
	auto   bool
	phase  string
}

func newSim(n int) *sim {
	s := &sim{nodeID: "node-alpha", auto: true, phase: "settled"}
	now := time.Now()
	for i := 0; i < n; i++ {
		s.peers = append(s.peers, &mesh.Peer{
			NodeID:   fmt.Sprintf("node-%d", i+1),
			Address:  fmt.Sprintf("10.0.0.%d:8787", i+1),
			Model:    "gemma-4-31b-abliterated",
			LastSeen: now,
		})
	}
	return s
}

// snapshot renders the current synthetic peer set through the production metric.
func (s *sim) snapshot() mesh.ConvergenceSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Copy slice header; Peer pointers are read-only during snapshot.
	peers := make([]*mesh.Peer, len(s.peers))
	copy(peers, s.peers)
	snap := mesh.SnapshotFromPeers(s.nodeID, peers, peerTimeout, healthInterval, floor)
	return snap
}

// dropOne marks the first currently-online peer as partitioned (stale + missed).
func (s *sim) dropOne() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.peers {
		if p.IsOnline(peerTimeout) {
			p.LastSeen = time.Now().Add(-30 * time.Second) // stale -> offline
			p.MissedChecks = mesh.MaxMissedChecks
			return
		}
	}
}

// healAll restores every peer to fully online, zero missed checks.
func (s *sim) healAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for _, p := range s.peers {
		p.LastSeen = now
		p.MissedChecks = 0
	}
}

// stepHeal nudges one partitioned peer one step closer to healthy, so the
// gauge is seen to *drain* gradually rather than snap to zero.
func (s *sim) stepHeal() {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for _, p := range s.peers {
		if p.MissedChecks > 0 {
			p.MissedChecks--
			if p.MissedChecks < mesh.MaxMissedChecks {
				p.LastSeen = now // back within timeout as it recovers
			}
			return
		}
	}
}

func (s *sim) setAuto(on bool) { s.mu.Lock(); s.auto = on; s.mu.Unlock() }
func (s *sim) isAuto() bool    { s.mu.Lock(); defer s.mu.Unlock(); return s.auto }
func (s *sim) setPhase(p string) { s.mu.Lock(); s.phase = p; s.mu.Unlock() }
func (s *sim) getPhase() string  { s.mu.Lock(); defer s.mu.Unlock(); return s.phase }

// runCycle drives the automatic demo: settle -> partition -> drain ->
// double-partition (below floor) -> drain -> repeat. Each beat ~1s.
func (s *sim) runCycle() {
	tick := time.NewTicker(1 * time.Second)
	defer tick.Stop()
	beat := 0
	for range tick.C {
		if !s.isAuto() {
			continue
		}
		switch {
		case beat == 3:
			s.setPhase("partition: one node lost (k=3, still at floor)")
			s.dropOne()
		case beat >= 4 && beat <= 7:
			s.setPhase("converging: state re-agreeing across survivors")
			s.stepHeal()
		case beat == 9:
			s.setPhase("DEEP partition: two nodes lost (k<floor, degraded)")
			s.dropOne()
			s.dropOne()
		case beat >= 10 && beat <= 15:
			s.setPhase("converging: links restored, draining")
			s.stepHeal()
			s.stepHeal()
		case beat >= 17:
			s.setPhase("settled: all replicas agree (E=0)")
			s.healAll()
			beat = -1 // reset cycle next tick
		}
		beat++
	}
}

func main() {
	port := flag.Int("port", 8799, "listen port")
	nodes := flag.Int("nodes", 4, "synthetic peer count (tetrahedral default 4)")
	flag.Parse()

	s := newSim(*nodes)
	go s.runCycle()

	mux := http.NewServeMux()

	mux.HandleFunc("GET /mesh/convergence", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, s.snapshot())
	})

	mux.HandleFunc("GET /mesh/convergence/stream", func(w http.ResponseWriter, r *http.Request) {
		fl, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "no flush", 500)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		t := time.NewTicker(500 * time.Millisecond)
		defer t.Stop()
		send := func() bool {
			snap := s.snapshot()
			b, _ := json.Marshal(struct {
				mesh.ConvergenceSnapshot
				Phase string `json:"phase"`
			}{snap, s.getPhase()})
			if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
				return false
			}
			fl.Flush()
			return true
		}
		if !send() {
			return
		}
		for {
			select {
			case <-r.Context().Done():
				return
			case <-t.C:
				if !send() {
					return
				}
			}
		}
	})

	mux.HandleFunc("POST /sim/partition", func(w http.ResponseWriter, r *http.Request) {
		s.setAuto(false)
		s.dropOne()
		writeJSON(w, s.snapshot())
	})
	mux.HandleFunc("POST /sim/heal", func(w http.ResponseWriter, r *http.Request) {
		s.setAuto(false)
		s.healAll()
		writeJSON(w, s.snapshot())
	})
	mux.HandleFunc("POST /sim/auto", func(w http.ResponseWriter, r *http.Request) {
		s.setAuto(r.URL.Query().Get("on") != "false")
		writeJSON(w, map[string]bool{"auto": s.isAuto()})
	})

	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, gaugeHTML)
	})

	addr := fmt.Sprintf(":%d", *port)
	log.Printf("convergence-demo: %d synthetic peers, floor k=%d", *nodes, floor)
	log.Printf("convergence-demo: open http://localhost%s", addr)
	if err := http.ListenAndServe(addr, withCORS(mux)); err != nil {
		log.Fatal(err)
	}
}

// withCORS allows the RigRun desktop (served from a different localhost port,
// e.g. :3456/:3472) to read the gauge stream + drive the /sim controls. Browsers
// block cross-origin fetch/EventSource without these headers — that was why the
// gauge sat at OFFLINE while curl worked. Reflects the request Origin so any
// local dev port is accepted; preflight (OPTIONS) is answered directly.
func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin == "" {
			origin = "*"
		}
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Vary", "Origin")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}
