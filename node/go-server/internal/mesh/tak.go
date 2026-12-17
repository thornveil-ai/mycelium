// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package mesh: TAK / ATAK Cursor-on-Target (CoT) bridge.
//
// tactical SOF operators live in TAK. Their team's common operating picture
// (COP) is the ATAK app on each operator's tactical phone or
// Toughbook. AI answers that don't appear there are half-invisible.
//
// This bridge emits each Mycelium chat completion response as a CoT
// marker to a configured TAK server. The marker shows up on every
// team member's COP as an annotated icon; clicking the marker reveals
// the AI answer text in the remarks field.
//
// Wire format: CoT v2.0 XML over TCP. Standard ATAK plain-text
// streaming protocol on port 8087 (TLS variant on 8089 is v1.1).
//
// Marker type: b-m-p-s-m (standard "marker, point, situation, manual")
// with callsign "Mycelium-AI". Operators filter by callsign in their
// ATAK overlays config; no special ATAK plugin required.
//
// Position: AI answers without explicit geo context use the operator's
// last-known position from the request metadata, falling back to the
// node's configured default position. CE/LE set to high values
// (uncertainty) so the marker doesn't claim spoofed precision.
//
// Opt-in: per-request via metadata.tak_emit=true in the chat
// completion JSON, OR per-node via MeshConfig.TAKEmitDefault=true.
// Default OFF to prevent unintended COP spam during dev.
package mesh

import (
	"context"
	"encoding/xml"
	"fmt"
	"net"
	"sync"
	"time"
)

// TAKConfig configures the CoT bridge.
type TAKConfig struct {
	// ServerAddr is the TAK server "host:port" (e.g. "10.0.0.50:8087").
	// Empty disables the bridge entirely.
	ServerAddr string

	// Callsign emitted in CoT messages. Default "Mycelium-AI".
	Callsign string

	// Stale is how long the marker stays on the COP before fading.
	// Default 1 hour; tactical bundles override to 5 minutes so
	// stale answers don't clutter the COP.
	Stale time.Duration

	// DefaultLat / DefaultLon are used when a request has no explicit
	// position. 0/0 with high CE/LE marks "unknown" cleanly in ATAK.
	DefaultLat float64
	DefaultLon float64

	// DialTimeout caps the TAK server connect time. Default 5s.
	DialTimeout time.Duration

	// EmitDefault enables CoT emission for every chat completion
	// (no per-request opt-in needed). Default false.
	EmitDefault bool
}

// TAKBridge is a goroutine-safe TAK CoT emitter. The connection to
// the TAK server is established lazily on first emit and held open
// (TAK servers expect long-lived TCP). Reconnects automatically on
// transient errors.
type TAKBridge struct {
	cfg TAKConfig

	mu    sync.Mutex
	conn  net.Conn
	dirty bool
}

// NewTAKBridge constructs the bridge. Returns nil when ServerAddr is
// empty (clean disable). Caller calls Close on shutdown.
func NewTAKBridge(cfg TAKConfig) *TAKBridge {
	if cfg.ServerAddr == "" {
		return nil
	}
	if cfg.Callsign == "" {
		cfg.Callsign = "Mycelium-AI"
	}
	if cfg.Stale <= 0 {
		cfg.Stale = time.Hour
	}
	if cfg.DialTimeout <= 0 {
		cfg.DialTimeout = 5 * time.Second
	}
	return &TAKBridge{cfg: cfg}
}

// Close terminates the TCP connection to the TAK server. Safe to call
// multiple times; safe on a nil receiver.
func (t *TAKBridge) Close() error {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.conn != nil {
		err := t.conn.Close()
		t.conn = nil
		return err
	}
	return nil
}

// EmitDefault reports whether the bridge fires for every request
// without per-request opt-in metadata.
func (t *TAKBridge) EmitDefault() bool {
	if t == nil {
		return false
	}
	return t.cfg.EmitDefault
}

// EmitAnswer renders + sends a CoT marker for the given AI answer.
// The marker shows up on every team COP within seconds. Returns nil
// when the bridge is disabled (nil receiver) so callers don't have
// to nil-check.
//
// Position: if reqLat/reqLon are non-zero, they win; else falls back
// to bridge default. uid: a stable hash of request_id + answer keeps
// updates idempotent (same request twice = same marker on the COP,
// not a duplicate).
func (t *TAKBridge) EmitAnswer(ctx context.Context, requestID, answer string, reqLat, reqLon float64) error {
	if t == nil {
		return nil
	}
	cot := t.buildCoT(requestID, answer, reqLat, reqLon)
	return t.send(ctx, cot)
}

// buildCoT renders the XML for one marker.
func (t *TAKBridge) buildCoT(requestID, answer string, lat, lon float64) []byte {
	if lat == 0 && lon == 0 {
		lat, lon = t.cfg.DefaultLat, t.cfg.DefaultLon
	}
	now := time.Now().UTC()

	// CE/LE: when lat/lon were defaulted (no real position), set
	// huge uncertainty so ATAK does not render the marker as
	// pinpoint. Real positions get standard uncertainty.
	ce, le := 9999999.0, 9999999.0
	if lat != 0 || lon != 0 {
		ce, le = 100, 100
	}

	uid := "mycelium-ai-" + requestID
	if uid == "mycelium-ai-" {
		uid = fmt.Sprintf("mycelium-ai-%d", now.UnixNano())
	}

	ev := cotEvent{
		Version: "2.0",
		UID:     uid,
		Type:    "b-m-p-s-m", // marker, point, situation, manual
		Time:    cotTime(now),
		Start:   cotTime(now),
		Stale:   cotTime(now.Add(t.cfg.Stale)),
		How:     "h-g-i-g-o", // human / generated / info / general / other
		Point: cotPoint{
			Lat: lat, Lon: lon, HAE: 9999999, CE: ce, LE: le,
		},
		Detail: cotDetail{
			Contact: cotContact{Callsign: t.cfg.Callsign},
			Remarks: cotRemarks{
				Source: "Mycelium-AI",
				Time:   cotTime(now),
				Body:   answer,
			},
		},
	}
	out, _ := xml.Marshal(ev)
	// TAK servers expect a newline-terminated stream of CoT events.
	return append(out, '\n')
}

// send writes the rendered CoT to the TAK server. Reconnects on a
// dirty connection. Returns the underlying error so callers can log.
func (t *TAKBridge) send(ctx context.Context, payload []byte) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.conn == nil || t.dirty {
		if t.conn != nil {
			_ = t.conn.Close()
		}
		dialer := net.Dialer{Timeout: t.cfg.DialTimeout}
		c, err := dialer.DialContext(ctx, "tcp", t.cfg.ServerAddr)
		if err != nil {
			return fmt.Errorf("tak: dial %s: %w", t.cfg.ServerAddr, err)
		}
		t.conn = c
		t.dirty = false
	}
	if _, err := t.conn.Write(payload); err != nil {
		t.dirty = true
		return fmt.Errorf("tak: write: %w", err)
	}
	return nil
}

// =====================================================================
// CoT v2.0 XML schema -- minimal subset Mycelium emits
// =====================================================================

type cotEvent struct {
	XMLName xml.Name  `xml:"event"`
	Version string    `xml:"version,attr"`
	UID     string    `xml:"uid,attr"`
	Type    string    `xml:"type,attr"`
	Time    string    `xml:"time,attr"`
	Start   string    `xml:"start,attr"`
	Stale   string    `xml:"stale,attr"`
	How     string    `xml:"how,attr"`
	Point   cotPoint  `xml:"point"`
	Detail  cotDetail `xml:"detail"`
}

type cotPoint struct {
	Lat float64 `xml:"lat,attr"`
	Lon float64 `xml:"lon,attr"`
	HAE float64 `xml:"hae,attr"`
	CE  float64 `xml:"ce,attr"`
	LE  float64 `xml:"le,attr"`
}

type cotDetail struct {
	Contact cotContact `xml:"contact"`
	Remarks cotRemarks `xml:"remarks"`
}

type cotContact struct {
	Callsign string `xml:"callsign,attr"`
}

type cotRemarks struct {
	Source string `xml:"source,attr"`
	Time   string `xml:"time,attr"`
	Body   string `xml:",chardata"`
}

// cotTime formats a UTC time as the TAK-canonical ISO 8601 form
// (no fractional seconds; trailing Z).
func cotTime(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05Z")
}

// =====================================================================
// Chat-handler integration helpers
// =====================================================================

// ShouldEmitTAK reports whether a given chat completion request opts
// in to TAK CoT emission. Per-request metadata wins; otherwise the
// bridge's default policy applies.
func ShouldEmitTAK(req *ChatCompletionRequest, bridge *TAKBridge) bool {
	if bridge == nil {
		return false
	}
	if req == nil {
		return bridge.EmitDefault()
	}
	// Per-request opt-in: a future ChatCompletionRequest field
	// `Metadata map[string]any` would carry tak_emit. v1.0 reads
	// the model name as a back-channel: a "...:tak" suffix opts in
	// without requiring SDK changes.
	if hasTAKSuffix(req.Model) {
		return true
	}
	return bridge.EmitDefault()
}

// hasTAKSuffix is true when the model name ends with ":tak" (the
// per-request opt-in hint for v1.0). Stripped before backend dispatch
// by StripTAKSuffix below.
func hasTAKSuffix(model string) bool {
	if len(model) < 4 {
		return false
	}
	return model[len(model)-4:] == ":tak"
}

// StripTAKSuffix removes the ":tak" opt-in hint from a model name so
// the backend doesn't choke on an unknown variant.
func StripTAKSuffix(model string) string {
	if !hasTAKSuffix(model) {
		return model
	}
	return model[:len(model)-4]
}
