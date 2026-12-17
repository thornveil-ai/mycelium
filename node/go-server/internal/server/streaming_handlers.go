// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"encoding/json"
	"log"
	"net/http"
	"strconv"

	"github.com/jeranaias/mycelium/internal/httputil"
	"github.com/jeranaias/mycelium/internal/streaming"
)

// getUserIDFromContext extracts the user ID from the request context.
// Delegates to httputil.GetUserID for use by extracted service packages.
func getUserIDFromContext(r *http.Request) string {
	return httputil.GetUserID(r)
}

// handleStreamMetrics handles GET /api/v1/streaming/metrics — return metrics snapshot.
//
// Supports query parameter ?format=prometheus to return metrics in Prometheus
// exposition format (text/plain; version=0.0.4). Default format is JSON.
//
// If the server has an ExtendedMetrics instance wired, the JSON response
// includes rate and latency percentile fields. Otherwise it falls back to
// the basic MetricsSnapshot.
func (s *Server) handleStreamMetrics(w http.ResponseWriter, r *http.Request) {
	format := r.URL.Query().Get("format")

	// Try extended metrics first, fall back to basic.
	extMetrics := s.extendedMetrics

	if extMetrics != nil {
		snap := extMetrics.ExtendedSnapshot()

		if format == "prometheus" {
			data := []byte(snap.FormatPrometheus())
			w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			w.WriteHeader(http.StatusOK)
			w.Write(data)
			return
		}

		data, err := json.Marshal(snap)
		if err != nil {
			log.Printf("METRICS_ENCODE_ERROR | err=%v", err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		w.WriteHeader(http.StatusOK)
		w.Write(data)
		return
	}

	// Fall back to basic StreamMetrics.
	metrics := s.streamMetrics
	if metrics == nil {
		// Return empty/zero metrics when not yet wired.
		metrics = streaming.NewStreamMetrics()
	}

	snapshot := metrics.Snapshot()

	if format == "prometheus" {
		data := []byte(streaming.FormatBasicPrometheus(snapshot))
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		w.WriteHeader(http.StatusOK)
		w.Write(data)
		return
	}

	data, err := json.Marshal(snapshot)
	if err != nil {
		log.Printf("METRICS_ENCODE_ERROR | err=%v", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	w.Write(data)
}
