// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package mesh

import (
	"log/slog"
	"testing"
	"time"
)

func TestLanguage_HintExtraction(t *testing.T) {
	cases := map[string]string{
		"":                        "",
		"gemma":                   "",
		"gemma:lang/zh":           "zh",
		"gemma:lang/tl":           "tl",
		"gemma:lang/ZH":           "zh", // case-insensitive
		"gemma:lang/zh:tak":       "zh", // composes with TAK suffix
		"llama-4-maverick:lang/ja": "ja",
		"gemma:tak":               "",   // not a language hint
		"gemma:lang/":             "",   // empty code
	}
	for in, want := range cases {
		if got := LanguageHint(in); got != want {
			t.Errorf("LanguageHint(%q)=%q want %q", in, got, want)
		}
	}
}

func TestLanguage_StripHintIdempotent(t *testing.T) {
	cases := map[string]string{
		"gemma":                   "gemma",
		"gemma:lang/zh":           "gemma",
		"gemma:lang/tl":           "gemma",
		"gemma:lang/zh:tak":       "gemma:tak", // preserves trailing TAK suffix
		"":                        "",
		"x:lang/ja:tak:lang/zh":   "x:tak:lang/zh", // strips first occurrence; chain handled per-call
	}
	for in, want := range cases {
		if got := StripLanguageHint(in); got != want {
			t.Errorf("StripLanguageHint(%q)=%q want %q", in, got, want)
		}
	}
}

func TestLanguage_PeerSpeaks(t *testing.T) {
	peer := &Peer{NodeID: "tom", Languages: []string{"en", "tl", "zh"}}
	cases := map[string]bool{
		"en":  true,
		"EN":  true, // case-insensitive
		"tl":  true,
		"zh":  true,
		"ja":  false,
		"":    false,
	}
	for code, want := range cases {
		if got := PeerSpeaks(peer, code); got != want {
			t.Errorf("PeerSpeaks(%q)=%v want %v", code, got, want)
		}
	}
	// Nil peer: never speaks anything.
	if PeerSpeaks(nil, "en") {
		t.Error("nil peer should not speak any language")
	}
	// Peer with no advertised languages: never speaks.
	if PeerSpeaks(&Peer{NodeID: "x"}, "en") {
		t.Error("peer with empty Languages should not speak any language")
	}
}

func TestLanguage_SelectPeerForLanguage_Match(t *testing.T) {
	r := NewRegistry(90*time.Second, slog.Default())
	defer r.Close()
	now := time.Now()
	r.Register(&Peer{
		NodeID: "english-only", Address: "127.0.0.1:1",
		Classification: "UNCLASS", ContextWindow: 4096,
		ThroughputTPS: 100, Reputation: 0.9,
		LastSeen: now,
		Languages: []string{"en"},
	})
	r.Register(&Peer{
		NodeID: "mandarin-spec", Address: "127.0.0.1:2",
		Classification: "UNCLASS", ContextWindow: 32768,
		ThroughputTPS: 80, Reputation: 0.85,
		LastSeen: now,
		Languages: []string{"en", "zh"},
	})
	r.Register(&Peer{
		NodeID: "tagalog-spec", Address: "127.0.0.1:3",
		Classification: "UNCLASS", ContextWindow: 16384,
		ThroughputTPS: 60, Reputation: 0.8,
		LastSeen: now,
		Languages: []string{"en", "tl"},
	})

	// Mandarin request: must pick the mandarin-spec peer.
	got := SelectPeerForLanguage(r, "zh", "moderate", "UNCLASS")
	if got == nil || got.NodeID != "mandarin-spec" {
		t.Errorf("got %v, want mandarin-spec", got)
	}
	// Tagalog request: must pick tagalog-spec.
	got = SelectPeerForLanguage(r, "tl", "moderate", "UNCLASS")
	if got == nil || got.NodeID != "tagalog-spec" {
		t.Errorf("got %v, want tagalog-spec", got)
	}
	// Korean request: no peer hosts ko -> nil.
	got = SelectPeerForLanguage(r, "ko", "moderate", "UNCLASS")
	if got != nil {
		t.Errorf("expected nil for unsupported language, got %v", got)
	}
}

func TestLanguage_SelectPeerForLanguage_RespectClassification(t *testing.T) {
	r := NewRegistry(90*time.Second, slog.Default())
	defer r.Close()
	now := time.Now()
	r.Register(&Peer{
		NodeID: "secret-mandarin", Address: "127.0.0.1:1",
		Classification: "SECRET", ContextWindow: 4096, ThroughputTPS: 50,
		Reputation: 0.9, LastSeen: now,
		Languages: []string{"zh"},
	})
	// Request at TS classification: SECRET-class peer cannot satisfy.
	if got := SelectPeerForLanguage(r, "zh", "moderate", "TS"); got != nil {
		t.Errorf("SECRET peer must not satisfy TS request, got %v", got)
	}
	// Request at UNCLASS: SECRET-class peer satisfies (handles up to its ceiling).
	if got := SelectPeerForLanguage(r, "zh", "moderate", "UNCLASS"); got == nil {
		t.Error("SECRET peer should satisfy UNCLASS request")
	}
}

func TestLanguage_SelectPeerForLanguage_NilSafe(t *testing.T) {
	if got := SelectPeerForLanguage(nil, "zh", "moderate", "UNCLASS"); got != nil {
		t.Errorf("nil registry must return nil, got %v", got)
	}
	r := NewRegistry(90*time.Second, slog.Default())
	defer r.Close()
	if got := SelectPeerForLanguage(r, "", "moderate", "UNCLASS"); got != nil {
		t.Errorf("empty code must return nil, got %v", got)
	}
}

func TestLanguage_IndoPacificListIsCanonical(t *testing.T) {
	// Sanity: documentation references this list; make sure the
	// expected codes are present so docs do not drift from code.
	required := []string{"en", "tl", "id", "ms", "zh", "vi", "tet", "km", "th", "ko", "ja"}
	have := map[string]bool{}
	for _, c := range IndoPacificLanguages {
		have[c] = true
	}
	for _, r := range required {
		if !have[r] {
			t.Errorf("IndoPacificLanguages missing required code %q", r)
		}
	}
}

func TestLanguage_PeerScoreBoundedAndSensible(t *testing.T) {
	// The internal scoring helper must produce a value in [0, 1] for
	// any reasonable peer, and prefer high-throughput / low-load /
	// high-reputation over the inverse.
	hot := &Peer{ThroughputTPS: 100, Load: 0.1, Reputation: 0.9}
	cold := &Peer{ThroughputTPS: 5, Load: 0.95, Reputation: 0.3}
	if languagePeerScore(hot, "moderate") <= languagePeerScore(cold, "moderate") {
		t.Errorf("hot peer should outscore cold peer")
	}
	if s := languagePeerScore(hot, "moderate"); s < 0 || s > 1 {
		t.Errorf("score=%v out of [0,1]", s)
	}
}
