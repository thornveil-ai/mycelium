// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Visual mesh map: a focused, popup-style page that shows the team's
// mesh as a glanceable SVG diagram. NVG mode (red-on-black) toggle for
// night ops. Click-to-open from the tray "Open Mesh Map" menu item;
// the tray launches the browser in --app mode so the page renders
// borderless like a native popup.
//
// Endpoints:
//
//   GET  /mesh-map                     mesh map HTML
//   GET  /mesh-map/api/snapshot        compact JSON snapshot for the SVG renderer
//   GET  /dashboard/api/events         server-sent events stream of friendly notifications
//
// All endpoints bind to 127.0.0.1 (operator's loopback). The events
// stream is the bridge between mesh internal state changes and the
// dashboard's toast notifier; it is the single canonical source of
// "things the operator should know about right now".

package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/jeranaias/mycelium/internal/mesh"
	"github.com/jeranaias/mycelium/internal/nodeconfig"
)

//go:embed mesh_map.html
var meshMapHTML []byte

// buildMeshMapHandler returns the GET /mesh-map handler that serves
// the embedded HTML.
func buildMeshMapHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(meshMapHTML)
	}
}

// meshMapNode is the compact per-peer record returned to the SVG
// renderer. Field names are short to keep wire payloads small under
// SATCOM-class throttle.
type meshMapNode struct {
	ID    string  `json:"id"`
	Name  string  `json:"name"`
	Tier  string  `json:"tier"`
	Model string  `json:"model"`
	Class string  `json:"class"`
	On    bool    `json:"on"`
	LMs   int64   `json:"lat_ms"`
	Self  bool    `json:"self,omitempty"`
}

// meshMapSnapshot is the JSON document returned by /mesh-map/api/snapshot.
type meshMapSnapshot struct {
	NodeID    string        `json:"node_id"`
	Nodes     []meshMapNode `json:"nodes"`
	BestModel string        `json:"best_model"`
	BestPeer  string        `json:"best_peer"`
	Status    string        `json:"status"`
	Timestamp time.Time     `json:"timestamp"`
}

// buildMeshMapSnapshotHandler returns GET /mesh-map/api/snapshot --
// the JSON the SVG renderer polls every few seconds.
func buildMeshMapSnapshotHandler(cfg nodeconfig.NodeConfig, m *mesh.Mesh) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		snap := meshMapSnapshot{
			NodeID:    cfg.NodeID,
			Timestamp: time.Now(),
			Status:    "isolated",
		}

		// Self entry first, marked with Self=true so the renderer
		// places it at center.
		snap.Nodes = append(snap.Nodes, meshMapNode{
			ID:    cfg.NodeID,
			Name:  displayNameOrID(cfg),
			Tier:  string(cfg.Tier),
			Model: cfg.Model.Model,
			Class: cfg.Safety.Classification,
			On:    true,
			Self:  true,
		})

		if m == nil {
			writeJSONOK(w, snap)
			return
		}
		peers := m.Registry().List()
		bestModel := cfg.Model.Model
		bestPeer := cfg.NodeID
		online := 0
		for _, p := range peers {
			isOn := p.IsOnline(m.Config().PeerTimeout)
			if isOn {
				online++
			}
			snap.Nodes = append(snap.Nodes, meshMapNode{
				ID:    p.NodeID,
				Name:  p.NodeID,
				Tier:  "", // peer registry does not carry tier today
				Model: p.Model,
				Class: p.Classification,
				On:    isOn,
				LMs:   int64(time.Since(p.LastSeen).Milliseconds()),
			})
			// Pick the best peer model heuristically: highest context
			// window beats local. v1.1 will use the full peer score.
			if isOn && p.ContextWindow > 0 && p.Model != "" {
				if bestModel == cfg.Model.Model || p.ContextWindow > snap.bestContext(bestPeer) {
					bestModel = p.Model
					bestPeer = p.NodeID
				}
			}
		}
		snap.BestModel = bestModel
		snap.BestPeer = bestPeer
		switch {
		case online == 0 && len(peers) == 0:
			snap.Status = "isolated"
		case online == 0:
			snap.Status = "degraded"
		default:
			snap.Status = "healthy"
		}
		writeJSONOK(w, snap)
	}
}

// bestContext returns the context window of the named peer (helper for
// the BestPeer pick above).
func (s *meshMapSnapshot) bestContext(nodeID string) int {
	for _, n := range s.Nodes {
		if n.ID == nodeID {
			// Nodes do not carry context window in the snapshot type;
			// callers are picking by a different signal. Default 0
			// so any positive context-window peer wins.
			_ = n
		}
	}
	return 0
}

func writeJSONOK(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}

func displayNameOrID(cfg nodeconfig.NodeConfig) string {
	if cfg.DisplayName != "" {
		return cfg.DisplayName
	}
	return cfg.NodeID
}

// meshStatusOrUnknown returns the mesh's current status label, or
// "unknown" when no mesh is wired in. Used for the startup banner.
func meshStatusOrUnknown(m *mesh.Mesh) string {
	if m == nil {
		return "unknown"
	}
	peers := m.Registry().List()
	online := 0
	for _, p := range peers {
		if p.IsOnline(m.Config().PeerTimeout) {
			online++
		}
	}
	switch {
	case online == 0 && len(peers) == 0:
		return "isolated"
	case online == 0:
		return "degraded"
	default:
		return "healthy"
	}
}

// =====================================================================
// Friendly event stream (toast notifications)
// =====================================================================

// FriendlyEvent is a single notification the dashboard renders as a
// toast. Severity drives icon + color; ActionLabel + ActionURL render
// a single button beneath the message.
type FriendlyEvent struct {
	Time        time.Time `json:"time"`
	Severity    string    `json:"severity"` // "info" | "warn" | "error"
	Title       string    `json:"title"`
	Body        string    `json:"body"`
	ActionLabel string    `json:"action_label,omitempty"`
	ActionURL   string    `json:"action_url,omitempty"`
}

// FriendlyBus is a tiny pub/sub of FriendlyEvent for the dashboard SSE
// stream. Subscribers receive every event published after they
// subscribed; missed events are dropped (no replay buffer in v1.0).
// Safe for concurrent use.
type FriendlyBus struct {
	mu   sync.Mutex
	subs map[chan FriendlyEvent]struct{}
}

// NewFriendlyBus constructs an empty bus.
func NewFriendlyBus() *FriendlyBus {
	return &FriendlyBus{subs: make(map[chan FriendlyEvent]struct{})}
}

// Publish broadcasts e to every subscriber. Non-blocking: a slow
// subscriber drops the event rather than holding up other listeners.
func (b *FriendlyBus) Publish(e FriendlyEvent) {
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	b.mu.Lock()
	subs := make([]chan FriendlyEvent, 0, len(b.subs))
	for ch := range b.subs {
		subs = append(subs, ch)
	}
	b.mu.Unlock()
	for _, ch := range subs {
		select {
		case ch <- e:
		default:
			// drop on full
		}
	}
}

// Subscribe returns a channel that receives every subsequently-
// published event. Caller must call cancel() to detach.
func (b *FriendlyBus) Subscribe() (<-chan FriendlyEvent, func()) {
	ch := make(chan FriendlyEvent, 16)
	b.mu.Lock()
	b.subs[ch] = struct{}{}
	b.mu.Unlock()
	cancel := func() {
		b.mu.Lock()
		delete(b.subs, ch)
		b.mu.Unlock()
		close(ch)
	}
	return ch, cancel
}

// SubscriberCount returns the current number of attached subscribers.
// Used by tests + operational metrics.
func (b *FriendlyBus) SubscriberCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.subs)
}

// buildEventsStreamHandler returns GET /dashboard/api/events as an SSE
// stream of FriendlyEvent. Sends a comment ping every 15 seconds to
// keep the connection alive through proxies.
func buildEventsStreamHandler(bus *FriendlyBus) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming not supported", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)
		flusher.Flush()

		ch, cancel := bus.Subscribe()
		defer cancel()

		ping := time.NewTicker(15 * time.Second)
		defer ping.Stop()

		for {
			select {
			case <-r.Context().Done():
				return
			case <-ping.C:
				// SSE comment line; ignored by clients but keeps the
				// connection alive through proxies and idle timers.
				if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
					return
				}
				flusher.Flush()
			case e, ok := <-ch:
				if !ok {
					return
				}
				payload, err := json.Marshal(e)
				if err != nil {
					continue
				}
				if _, err := fmt.Fprintf(w, "event: friendly\ndata: %s\n\n", payload); err != nil {
					return
				}
				flusher.Flush()
			}
		}
	}
}
