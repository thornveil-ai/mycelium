// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package router

import (
	"testing"
)

func TestDefaultCapabilityMatrix_AllTiersPresent(t *testing.T) {	t.Parallel()

	matrix := DefaultCapabilityMatrix()

	allTiers := []Tier{
		TierCache, TierLocal, TierAuto, TierCloud,
		TierHaiku, TierSonnet, TierOpus, TierGpt4o,
	}

	for _, tier := range allTiers {
		if _, ok := matrix[tier]; !ok {
			t.Errorf("missing tier %s in capability matrix", tier)
		}
	}

	if len(matrix) != len(allTiers) {
		t.Errorf("expected %d tiers, got %d", len(allTiers), len(matrix))
	}
}

func TestDefaultCapabilityMatrix_CacheNoVision(t *testing.T) {	t.Parallel()

	matrix := DefaultCapabilityMatrix()
	cache := matrix[TierCache]

	if cache.SupportsVision {
		t.Error("cache tier should not support vision")
	}
	if cache.SupportsTools {
		t.Error("cache tier should not support tools")
	}
	if cache.SpeedRating != 1.0 {
		t.Errorf("cache speed rating = %f, want 1.0", cache.SpeedRating)
	}
	if cache.QualityRating != 0.0 {
		t.Errorf("cache quality rating = %f, want 0.0", cache.QualityRating)
	}
	if cache.CostPerMToken != 0.0 {
		t.Errorf("cache cost = %f, want 0.0", cache.CostPerMToken)
	}
}

func TestDefaultCapabilityMatrix_OpusHighestQuality(t *testing.T) {	t.Parallel()

	matrix := DefaultCapabilityMatrix()
	opus := matrix[TierOpus]

	if opus.QualityRating != 1.0 {
		t.Errorf("opus quality rating = %f, want 1.0", opus.QualityRating)
	}

	// Verify Opus has the highest quality among all tiers.
	for tier, caps := range matrix {
		if tier == TierOpus {
			continue
		}
		if caps.QualityRating > opus.QualityRating {
			t.Errorf("tier %s has higher quality (%f) than Opus (%f)",
				tier, caps.QualityRating, opus.QualityRating)
		}
	}
}

func TestMeetsRequirements_VisionRequired_LocalFails(t *testing.T) {	t.Parallel()

	caps := GetCapabilities(TierLocal)
	reqs := CapabilityRequirements{NeedsVision: true}

	meets, reason := MeetsRequirements(caps, reqs)
	if meets {
		t.Error("local tier should not meet vision requirements")
	}
	if reason == "" {
		t.Error("expected a reason for failure")
	}
}

func TestMeetsRequirements_ToolsRequired_CacheFails(t *testing.T) {	t.Parallel()

	caps := GetCapabilities(TierCache)
	reqs := CapabilityRequirements{NeedsTools: true}

	meets, reason := MeetsRequirements(caps, reqs)
	if meets {
		t.Error("cache tier should not meet tools requirements")
	}
	if reason == "" {
		t.Error("expected a reason for failure")
	}
}

func TestMeetsRequirements_ContextWindow_LocalTooSmall(t *testing.T) {	t.Parallel()

	caps := GetCapabilities(TierLocal)
	reqs := CapabilityRequirements{MinContextWindow: 100000}

	meets, reason := MeetsRequirements(caps, reqs)
	if meets {
		t.Error("local tier (8192 ctx) should not meet 100000 context window requirement")
	}
	if reason == "" {
		t.Error("expected a reason for failure")
	}
}

func TestMeetsRequirements_AllMet(t *testing.T) {	t.Parallel()

	caps := GetCapabilities(TierSonnet)
	reqs := CapabilityRequirements{
		NeedsVision:      true,
		NeedsTools:       true,
		MinContextWindow:  50000,
		NeedsJSON:        true,
	}

	meets, reason := MeetsRequirements(caps, reqs)
	if !meets {
		t.Errorf("sonnet should meet all requirements, but failed: %s", reason)
	}
	if reason != "" {
		t.Errorf("expected empty reason, got: %s", reason)
	}
}

func TestDetectRequirements_ImageAttachment(t *testing.T) {	t.Parallel()

	reqs := DetectRequirements("describe this image", []string{"photo.png"})
	if !reqs.NeedsVision {
		t.Error("should detect vision requirement from .png attachment")
	}

	reqs = DetectRequirements("describe this", []string{"photo.jpg"})
	if !reqs.NeedsVision {
		t.Error("should detect vision requirement from .jpg attachment")
	}

	reqs = DetectRequirements("describe this", []string{"photo.webp"})
	if !reqs.NeedsVision {
		t.Error("should detect vision requirement from .webp attachment")
	}
}

func TestDetectRequirements_ToolKeywords(t *testing.T) {	t.Parallel()

	toolQueries := []string{
		"search for golang best practices",
		"browse the documentation",
		"calculate the total cost",
		"run the test suite",
		"execute this command",
	}

	for _, q := range toolQueries {
		reqs := DetectRequirements(q, nil)
		if !reqs.NeedsTools {
			t.Errorf("should detect tools requirement from query %q", q)
		}
	}
}

func TestDetectRequirements_JSONRequest(t *testing.T) {	t.Parallel()

	reqs := DetectRequirements("return the data as json", nil)
	if !reqs.NeedsJSON {
		t.Error("should detect JSON requirement from 'json' in query")
	}

	reqs = DetectRequirements("give me structured output", nil)
	if !reqs.NeedsJSON {
		t.Error("should detect JSON requirement from 'structured output' in query")
	}
}

func TestDetectRequirements_PlainQuery(t *testing.T) {	t.Parallel()

	reqs := DetectRequirements("what is Go", nil)
	if reqs.NeedsVision {
		t.Error("plain query should not need vision")
	}
	if reqs.NeedsTools {
		t.Error("plain query should not need tools")
	}
	if reqs.NeedsJSON {
		t.Error("plain query should not need JSON")
	}
}

func TestFilterEligibleTiers_VisionFilter(t *testing.T) {	t.Parallel()

	allTiers := []Tier{
		TierCache, TierLocal, TierAuto, TierCloud,
		TierHaiku, TierSonnet, TierOpus, TierGpt4o,
	}
	reqs := CapabilityRequirements{NeedsVision: true}

	eligible := FilterEligibleTiers(allTiers, reqs)

	// Cache and Local don't support vision; should be excluded.
	for _, tier := range eligible {
		if tier == TierCache || tier == TierLocal {
			t.Errorf("tier %s should not be eligible (no vision support)", tier)
		}
	}

	// Should have 6 eligible tiers (Auto, Cloud, Haiku, Sonnet, Opus, Gpt4o).
	if len(eligible) != 6 {
		t.Errorf("expected 6 eligible tiers with vision, got %d", len(eligible))
	}
}

func TestFilterEligibleTiers_NoFilter(t *testing.T) {	t.Parallel()

	allTiers := []Tier{
		TierCache, TierLocal, TierAuto, TierCloud,
		TierHaiku, TierSonnet, TierOpus, TierGpt4o,
	}
	reqs := CapabilityRequirements{}

	eligible := FilterEligibleTiers(allTiers, reqs)

	if len(eligible) != len(allTiers) {
		t.Errorf("expected all %d tiers eligible with no requirements, got %d",
			len(allTiers), len(eligible))
	}
}
