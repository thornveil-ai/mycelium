// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package research

import (
	"testing"
)

func TestIsLowQualityDomain_ExactMatch(t *testing.T) {
	tests := []struct {
		domain string
		want   bool
	}{
		{"reddit.com", true},
		{"quora.com", true},
		{"medium.com", true},
		{"twitter.com", true},
		{"x.com", true},
		{"linkedin.com", true},
		{"vetromebel.com", true},
		// Legitimate domains
		{"iter.org", false},
		{"iaea.org", false},
		{"energy.gov", false},
		{"congress.gov", false},
		{"nature.com", false},
		{"science.org", false},
		{"mit.edu", false},
		{"reuters.com", false},
	}

	for _, tc := range tests {
		got := isLowQualityDomain(tc.domain)
		if got != tc.want {
			t.Errorf("isLowQualityDomain(%q) = %v, want %v", tc.domain, got, tc.want)
		}
	}
}

func TestIsLowQualityDomain_Subdomains(t *testing.T) {
	tests := []struct {
		domain string
		want   bool
	}{
		{"old.reddit.com", true},
		{"np.reddit.com", true},
		{"m.facebook.com", true},
		{"mobile.twitter.com", true},
		{"www.quora.com", true},
		// Legitimate subdomains that shouldn't match
		{"energy.mit.edu", false},
		{"news.google.com", false},
		{"blog.nature.com", false},
	}

	for _, tc := range tests {
		got := isLowQualityDomain(tc.domain)
		if got != tc.want {
			t.Errorf("isLowQualityDomain(%q) = %v, want %v", tc.domain, got, tc.want)
		}
	}
}

func TestFilterLowQualityResults(t *testing.T) {
	input := []SearchResult{
		{Title: "Good Source", URL: "https://iter.org/article", Domain: "iter.org"},
		{Title: "Reddit Post", URL: "https://reddit.com/r/fusion/123", Domain: "reddit.com"},
		{Title: "IAEA Report", URL: "https://iaea.org/report", Domain: "iaea.org"},
		{Title: "Quora Answer", URL: "https://quora.com/answer", Domain: "quora.com"},
		{Title: "Nature Paper", URL: "https://nature.com/paper", Domain: "nature.com"},
	}

	filtered := filterLowQualityResults(input)

	if len(filtered) != 3 {
		t.Fatalf("expected 3 results after filtering, got %d", len(filtered))
	}

	expectedDomains := []string{"iter.org", "iaea.org", "nature.com"}
	for i, want := range expectedDomains {
		if filtered[i].Domain != want {
			t.Errorf("filtered[%d].Domain = %q, want %q", i, filtered[i].Domain, want)
		}
	}
}

func TestFilterLowQualityResults_AllGood(t *testing.T) {
	input := []SearchResult{
		{Title: "A", Domain: "iter.org"},
		{Title: "B", Domain: "energy.gov"},
	}

	filtered := filterLowQualityResults(input)
	if len(filtered) != 2 {
		t.Errorf("expected 2 results (none filtered), got %d", len(filtered))
	}
}

func TestFilterLowQualityResults_AllBad(t *testing.T) {
	input := []SearchResult{
		{Title: "A", Domain: "reddit.com"},
		{Title: "B", Domain: "quora.com"},
	}

	filtered := filterLowQualityResults(input)
	if len(filtered) != 0 {
		t.Errorf("expected 0 results (all filtered), got %d", len(filtered))
	}
}

func TestExtractDomain(t *testing.T) {
	tests := []struct {
		rawURL string
		want   string
	}{
		{"https://www.iter.org/article", "iter.org"},
		{"https://energy.mit.edu/paper", "energy.mit.edu"},
		{"http://reddit.com/r/fusion", "reddit.com"},
		{"https://old.reddit.com/r/test", "old.reddit.com"},
		{"", ""},
	}

	for _, tc := range tests {
		got := extractDomain(tc.rawURL)
		if got != tc.want {
			t.Errorf("extractDomain(%q) = %q, want %q", tc.rawURL, got, tc.want)
		}
	}
}
