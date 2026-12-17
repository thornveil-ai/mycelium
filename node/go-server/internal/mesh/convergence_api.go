package mesh

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// handleConvergence returns a single observable-convergence snapshot.
//
// GET /mesh/convergence
func (m *Mesh) handleConvergence(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, m.ConvergenceSnapshot())
}

// handleConvergenceStream emits a convergence snapshot as a Server-Sent Event
// roughly twice per second, for the live operator gauge. The stream ends when
// the client disconnects (request context cancellation).
//
// GET /mesh/convergence/stream
func (m *Mesh) handleConvergenceStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	ctx := r.Context()

	// Emit one immediately so the gauge populates without waiting a tick.
	if !writeConvergenceEvent(w, flusher, m.ConvergenceSnapshot()) {
		return
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !writeConvergenceEvent(w, flusher, m.ConvergenceSnapshot()) {
				return
			}
		}
	}
}

// writeConvergenceEvent serializes a snapshot as an SSE "data:" frame and
// flushes it. Returns false if the write failed (client gone).
func writeConvergenceEvent(w http.ResponseWriter, flusher http.Flusher, snap ConvergenceSnapshot) bool {
	payload, err := json.Marshal(snap)
	if err != nil {
		return false
	}
	if _, err := fmt.Fprintf(w, "event: convergence\ndata: %s\n\n", payload); err != nil {
		return false
	}
	flusher.Flush()
	return true
}
