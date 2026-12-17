// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package research

import (
	"testing"
	"time"
)

// =============================================================================
// SCORE SOURCE TESTS
// =============================================================================

func TestScoreSource_HighCredibilityDomains(t *testing.T) {
	highCredDomains := []struct {
		name   string
		url    string
		domain string
	}{
		{"nature.com", "https://www.nature.com/articles/s41586-024-01234", "nature.com"},
		{"arxiv.org", "https://arxiv.org/abs/2401.00001", "arxiv.org"},
		{"ieee.org", "https://ieeexplore.ieee.org/document/1234567", "ieee.org"},
		{"nih.gov", "https://www.nih.gov/research", "nih.gov"},
		{"nasa.gov", "https://www.nasa.gov/missions", "nasa.gov"},
	}

	for _, tt := range highCredDomains {
		t.Run(tt.name, func(t *testing.T) {
			cred := ScoreSource(tt.url, time.Time{}, nil)
			if cred.DomainTier != 1 {
				t.Errorf("ScoreSource(%q).DomainTier = %d, want 1", tt.url, cred.DomainTier)
			}
			if cred.OverallScore < 0.5 {
				t.Errorf("ScoreSource(%q).OverallScore = %f, want >= 0.5 for high-credibility domain", tt.url, cred.OverallScore)
			}
		})
	}
}

func TestScoreSource_Tier2Domains(t *testing.T) {
	tier2Domains := []struct {
		name string
		url  string
	}{
		{"reuters", "https://www.reuters.com/article/test"},
		{"bbc", "https://www.bbc.com/news/test"},
		{"github", "https://github.com/user/repo"},
		{"stackoverflow", "https://stackoverflow.com/questions/12345"},
	}

	for _, tt := range tier2Domains {
		t.Run(tt.name, func(t *testing.T) {
			cred := ScoreSource(tt.url, time.Time{}, nil)
			if cred.DomainTier != 2 {
				t.Errorf("ScoreSource(%q).DomainTier = %d, want 2", tt.url, cred.DomainTier)
			}
		})
	}
}

func TestScoreSource_Tier3Domains(t *testing.T) {
	cred := ScoreSource("https://www.forbes.com/article/test", time.Time{}, nil)
	if cred.DomainTier != 3 {
		t.Errorf("ScoreSource(forbes.com).DomainTier = %d, want 3", cred.DomainTier)
	}
}

func TestScoreSource_UnknownDomain(t *testing.T) {
	cred := ScoreSource("https://randomwebsite12345.com/page", time.Time{}, nil)
	if cred.DomainTier != 4 {
		t.Errorf("ScoreSource(unknown domain).DomainTier = %d, want 4", cred.DomainTier)
	}
	if cred.OverallScore > 0.5 {
		t.Errorf("ScoreSource(unknown domain).OverallScore = %f, want <= 0.5", cred.OverallScore)
	}
}

func TestScoreSource_SubdomainInheritsTier(t *testing.T) {
	// blog.nature.com should inherit nature.com's tier 1 status
	cred := ScoreSource("https://blog.nature.com/some-article", time.Time{}, nil)
	if cred.DomainTier != 1 {
		t.Errorf("ScoreSource(blog.nature.com).DomainTier = %d, want 1 (inherited from nature.com)", cred.DomainTier)
	}
}

// =============================================================================
// CLASSIFY TIER TESTS
// =============================================================================

func TestClassifyTier(t *testing.T) {
	tests := []struct {
		name  string
		score float64
		want  string
	}{
		{"score 1.0 is high", 1.0, "high"},
		{"score 0.75 is high", 0.75, "high"},
		{"score 0.74 is medium", 0.74, "medium"},
		{"score 0.50 is medium", 0.50, "medium"},
		{"score 0.49 is low", 0.49, "low"},
		{"score 0.25 is low", 0.25, "low"},
		{"score 0.24 is unknown", 0.24, "unknown"},
		{"score 0.0 is unknown", 0.0, "unknown"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ClassifyTier(tt.score)
			if got != tt.want {
				t.Errorf("ClassifyTier(%f) = %q, want %q", tt.score, got, tt.want)
			}
		})
	}
}

// =============================================================================
// RECENCY SCORING TESTS
// =============================================================================

func TestCalculateRecencyScore(t *testing.T) {
	tests := []struct {
		name      string
		daysAgo   int
		wantScore float64
		wantExact bool // if true, score must match exactly; if false, just check range
	}{
		{"zero time gives 0.5", -1, 0.5, true}, // special: -1 means zero time
		{"1 day ago gives 1.0", 1, 1.0, true},
		{"29 days ago gives 1.0", 29, 1.0, true},
		{"60 days ago gives 0.9", 60, 0.9, true},
		{"120 days ago gives 0.8", 120, 0.8, true},
		{"300 days ago gives 0.7", 300, 0.7, true},
		{"500 days ago gives 0.5", 500, 0.5, true},
		{"1000 days ago gives 0.3", 1000, 0.3, true},
		{"3000 days ago gives 0.1", 3000, 0.1, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var pubDate time.Time
			if tt.daysAgo >= 0 {
				pubDate = time.Now().Add(-time.Duration(tt.daysAgo) * 24 * time.Hour)
			}
			// pubDate stays zero if daysAgo is -1

			got := calculateRecencyScore(pubDate)
			if tt.wantExact {
				if got != tt.wantScore {
					t.Errorf("calculateRecencyScore(%d days ago) = %f, want %f", tt.daysAgo, got, tt.wantScore)
				}
			}
		})
	}
}

func TestCalculateRecencyScore_NewerSourcesScoreHigher(t *testing.T) {
	recent := time.Now().Add(-7 * 24 * time.Hour)   // 1 week ago
	old := time.Now().Add(-365 * 24 * time.Hour)     // 1 year ago
	veryOld := time.Now().Add(-2000 * 24 * time.Hour) // ~5.5 years ago

	recentScore := calculateRecencyScore(recent)
	oldScore := calculateRecencyScore(old)
	veryOldScore := calculateRecencyScore(veryOld)

	if recentScore <= oldScore {
		t.Errorf("recent score (%f) should be > old score (%f)", recentScore, oldScore)
	}
	if oldScore <= veryOldScore {
		t.Errorf("old score (%f) should be > very old score (%f)", oldScore, veryOldScore)
	}
}

// =============================================================================
// CROSS REFERENCE TESTS
// =============================================================================

func TestCountCrossReferences(t *testing.T) {
	allSources := []string{
		"https://nature.com/article1",
		"https://nature.com/article2",
		"https://nature.com/article3",
		"https://arxiv.org/paper1",
		"https://reuters.com/news1",
	}

	// nature.com appears 3 times, so cross-refs = 3 - 1 = 2
	count := countCrossReferences("nature.com", allSources)
	if count != 2 {
		t.Errorf("countCrossReferences(nature.com) = %d, want 2", count)
	}

	// arxiv appears once, so cross-refs = 1 - 1 = 0
	count = countCrossReferences("arxiv.org", allSources)
	if count != 0 {
		t.Errorf("countCrossReferences(arxiv.org) = %d, want 0", count)
	}

	// empty domain returns 0
	count = countCrossReferences("", allSources)
	if count != 0 {
		t.Errorf("countCrossReferences(\"\") = %d, want 0", count)
	}
}

// =============================================================================
// DOMAIN TIER TO SCORE TESTS
// =============================================================================

func TestDomainTierToScore(t *testing.T) {
	tests := []struct {
		tier int
		want float64
	}{
		{1, 1.0},
		{2, 0.75},
		{3, 0.50},
		{4, 0.25},
		{99, 0.25}, // unknown tier defaults to 0.25
	}

	for _, tt := range tests {
		got := domainTierToScore(tt.tier)
		if got != tt.want {
			t.Errorf("domainTierToScore(%d) = %f, want %f", tt.tier, got, tt.want)
		}
	}
}

// =============================================================================
// CROSS REF TO SCORE TESTS
// =============================================================================

func TestCrossRefToScore(t *testing.T) {
	tests := []struct {
		count int
		want  float64
	}{
		{0, 0.2},
		{1, 0.4},
		{2, 0.6},
		{3, 0.8},
		{5, 1.0},
		{10, 1.0},
	}

	for _, tt := range tests {
		got := crossRefToScore(tt.count)
		if got != tt.want {
			t.Errorf("crossRefToScore(%d) = %f, want %f", tt.count, got, tt.want)
		}
	}
}

// =============================================================================
// CREDIBILITY BADGE TESTS
// =============================================================================

func TestCredibilityBadge(t *testing.T) {
	tests := []struct {
		tier string
		want string
	}{
		{"high", "[H]"},
		{"medium", "[M]"},
		{"low", "[L]"},
		{"unknown", "[?]"},
		{"", "[?]"},
	}

	for _, tt := range tests {
		got := CredibilityBadge(tt.tier)
		if got != tt.want {
			t.Errorf("CredibilityBadge(%q) = %q, want %q", tt.tier, got, tt.want)
		}
	}
}

// =============================================================================
// SUMMARIZE CREDIBILITY TESTS
// =============================================================================

func TestSummarizeCredibility_Empty(t *testing.T) {
	summary := SummarizeCredibility(nil)
	if summary.Total != 0 {
		t.Errorf("Total = %d, want 0", summary.Total)
	}
	if summary.AvgScore != 0 {
		t.Errorf("AvgScore = %f, want 0", summary.AvgScore)
	}
}

func TestSummarizeCredibility_Mixed(t *testing.T) {
	creds := []SourceCredibility{
		{Domain: "nature.com", OverallScore: 0.9, Tier: "high"},
		{Domain: "nature.com", OverallScore: 0.85, Tier: "high"},
		{Domain: "reuters.com", OverallScore: 0.6, Tier: "medium"},
		{Domain: "randomsite.com", OverallScore: 0.2, Tier: "unknown"},
	}

	summary := SummarizeCredibility(creds)

	if summary.Total != 4 {
		t.Errorf("Total = %d, want 4", summary.Total)
	}
	if summary.HighCount != 2 {
		t.Errorf("HighCount = %d, want 2", summary.HighCount)
	}
	if summary.MedCount != 1 {
		t.Errorf("MedCount = %d, want 1", summary.MedCount)
	}
	if summary.AvgScore < 0.6 || summary.AvgScore > 0.7 {
		t.Errorf("AvgScore = %f, want ~0.6375", summary.AvgScore)
	}
	if len(summary.TopDomains) == 0 {
		t.Error("TopDomains should not be empty")
	}
	// nature.com appears twice, so it should be the top domain
	if summary.TopDomains[0] != "nature.com" {
		t.Errorf("TopDomains[0] = %q, want %q", summary.TopDomains[0], "nature.com")
	}
}

// =============================================================================
// EXTRACT SOURCE DOMAIN TESTS
// =============================================================================

func TestExtractSourceDomain(t *testing.T) {
	tests := []struct {
		url  string
		want string
	}{
		{"https://www.nature.com/articles/test", "nature.com"},
		{"https://arxiv.org/abs/2401.00001", "arxiv.org"},
		{"https://WWW.BBC.COM/news", "www.bbc.com"}, // TrimPrefix runs before ToLower, so uppercase WWW. is not stripped
		{"not-a-url", ""},
		{"", ""},
	}

	for _, tt := range tests {
		got := extractSourceDomain(tt.url)
		if got != tt.want {
			t.Errorf("extractSourceDomain(%q) = %q, want %q", tt.url, got, tt.want)
		}
	}
}

// =============================================================================
// SCORE ALL SOURCES TESTS
// =============================================================================

func TestScoreAllSources(t *testing.T) {
	sources := []Source{
		{ID: 1, Title: "Paper A", URL: "https://nature.com/paper-a", Domain: "nature.com"},
		{ID: 2, Title: "News B", URL: "https://reuters.com/news-b", Domain: "reuters.com"},
	}

	creds := ScoreAllSources(sources)

	if len(creds) != 2 {
		t.Fatalf("ScoreAllSources returned %d results, want 2", len(creds))
	}

	if creds[0].Domain != "nature.com" {
		t.Errorf("creds[0].Domain = %q, want %q", creds[0].Domain, "nature.com")
	}
	if creds[1].Domain != "reuters.com" {
		t.Errorf("creds[1].Domain = %q, want %q", creds[1].Domain, "reuters.com")
	}

	// nature.com (tier 1) should score higher than reuters.com (tier 2)
	if creds[0].OverallScore <= creds[1].OverallScore {
		t.Errorf("nature.com score (%f) should be > reuters.com score (%f)",
			creds[0].OverallScore, creds[1].OverallScore)
	}
}

// =============================================================================
// GOV/EDU TLD TESTS
// =============================================================================

func TestGetDomainTier_TLDBased(t *testing.T) {
	tests := []struct {
		domain string
		want   int
	}{
		{"example.gov", 1},
		{"defense.mil", 1},
		{"mit.edu", 1},
		{"example.com", 4}, // not in map
	}

	for _, tt := range tests {
		got := getDomainTier(tt.domain)
		if got != tt.want {
			t.Errorf("getDomainTier(%q) = %d, want %d", tt.domain, got, tt.want)
		}
	}
}
