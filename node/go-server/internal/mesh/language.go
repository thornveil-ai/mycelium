// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package mesh: multi-language tactical inference pool.
//
// tactical operates across the Indo-Pacific. Different team devices may
// host different language-specialized models (Toughbook 1 has a
// Tagalog-tuned Llama, Toughbook 2 has Mandarin, the team server has
// general English Gemma). When an operator asks "translate this
// Mandarin document," Mycelium should route the request to the
// teammate hosting the Mandarin model rather than to whoever
// happens to score best on generic latency.
//
// Wire format: peers advertise their hosted languages as ISO 639-1
// codes ("en", "tl", "id", "zh", "vi", "tet", "ko", "ja"). Operators
// opt in per-request via model name suffix:
//
//   "gemma:lang/zh"   -> route to a peer that advertises "zh"
//   "gemma:lang/tl"   -> route to a peer that advertises "tl"
//
// Backwards-compatible: requests without :lang/<code> route via the
// existing peer score (latency + load + reputation).
//
// v1.1 path: free-text language detection in the operator's prompt
// ("translate this to Mandarin"); requires either a small classifier
// or an upstream LLM call. Out of scope for v1.0 because reliability
// matters more than ergonomics for life-on-the-line tooling.
package mesh

import "strings"

// IndoPacificLanguages is the canonical set of language codes the
// tactical tactical pool supports out of the box. Operators can
// configure others; these are the defaults the documentation +
// recommender mention.
var IndoPacificLanguages = []string{
	"en",  // English (operator default)
	"tl",  // Tagalog (Filipino)
	"id",  // Indonesian (Bahasa Indonesia)
	"ms",  // Malay (Bahasa Melayu)
	"zh",  // Mandarin Chinese
	"vi",  // Vietnamese
	"tet", // Tetum (Timor-Leste)
	"km",  // Khmer (Cambodian)
	"th",  // Thai
	"ko",  // Korean
	"ja",  // Japanese
}

// LanguageHint extracts the language code from a chat completion
// request's model field. Format: "<base-model>:lang/<code>".
// Returns empty string when no hint is present.
func LanguageHint(model string) string {
	idx := strings.Index(model, ":lang/")
	if idx < 0 {
		return ""
	}
	rest := model[idx+len(":lang/"):]
	// Strip any further suffix (e.g. ":lang/zh:tak" composes with TAK).
	if colon := strings.Index(rest, ":"); colon >= 0 {
		rest = rest[:colon]
	}
	return strings.ToLower(strings.TrimSpace(rest))
}

// StripLanguageHint removes the ":lang/<code>" segment from a model
// name. Idempotent. Used to normalize the model name before backend
// dispatch so the backend never sees the routing hint.
func StripLanguageHint(model string) string {
	idx := strings.Index(model, ":lang/")
	if idx < 0 {
		return model
	}
	rest := model[idx+len(":lang/"):]
	colon := strings.Index(rest, ":")
	if colon < 0 {
		return model[:idx]
	}
	// Preserve any composed suffix that follows (e.g. ":tak").
	return model[:idx] + rest[colon:]
}

// PeerSpeaks reports whether the peer advertises the given language
// code. Empty peer.Languages means "no language hint advertised";
// returns false. Comparison is case-insensitive on the language code.
func PeerSpeaks(peer *Peer, code string) bool {
	if peer == nil || code == "" || len(peer.Languages) == 0 {
		return false
	}
	want := strings.ToLower(code)
	for _, l := range peer.Languages {
		if strings.EqualFold(l, want) {
			return true
		}
	}
	return false
}

// SelectPeerForLanguage returns the best online peer that advertises
// the requested language, or nil if none. Uses the registry's existing
// SelectBest for tie-breaking among language-capable peers.
//
// Returns nil also when code is empty (caller should fall back to the
// normal SelectBest path with no language constraint).
func SelectPeerForLanguage(reg PeerRegistry, code, complexity, classification string) *Peer {
	if reg == nil || code == "" {
		return nil
	}
	candidates := reg.GetCapable(0, classification)
	if len(candidates) == 0 {
		return nil
	}
	// Filter to language-capable peers + score the survivors via the
	// registry's normal best-pick. We do that by walking the slice
	// rather than calling SelectBest directly so we can apply the
	// language filter first.
	var best *Peer
	var bestScore float64
	for _, p := range candidates {
		if !PeerSpeaks(p, code) {
			continue
		}
		s := languagePeerScore(p, complexity)
		if best == nil || s > bestScore {
			best, bestScore = p, s
		}
	}
	return best
}

// languagePeerScore is a small score combining throughput, load, and
// reputation. Mirrors the loadbalancer's logic so language-aware
// selection ranks peers consistently with the default path. Inlined
// here rather than calling into loadbalancer.go to avoid a dep cycle
// during construction.
func languagePeerScore(p *Peer, _ string) float64 {
	if p == nil {
		return 0
	}
	throughput := p.ThroughputTPS / 200.0
	if throughput > 1 {
		throughput = 1
	}
	load := 1 - p.Load
	if load < 0 {
		load = 0
	}
	reputation := p.Reputation
	if reputation > 1 {
		reputation = 1
	}
	if reputation < 0 {
		reputation = 0
	}
	return 0.4*throughput + 0.4*load + 0.2*reputation
}
