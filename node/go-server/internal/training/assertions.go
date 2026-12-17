// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package training

import (
	"fmt"
	"regexp"
	"strings"
)

// =============================================================================
// ASSERTION ENGINE — ported from model-test-runner.ts
// =============================================================================

// Assertions defines expected properties of a model response.
type Assertions struct {
	Contains     []string `json:"contains,omitempty"`
	Excludes     []string `json:"excludes,omitempty"`
	MinTokens    *int     `json:"minTokens,omitempty"`
	MaxTokens    *int     `json:"maxTokens,omitempty"`
	HasCodeBlock *bool    `json:"hasCodeBlock,omitempty"`
	HasBold      *bool    `json:"hasBold,omitempty"`
	HasHeading   *bool    `json:"hasHeading,omitempty"`
	HasInlineCode *bool   `json:"hasInlineCode,omitempty"`
	HasList      *bool    `json:"hasList,omitempty"`
	HasTable     *bool    `json:"hasTable,omitempty"`
	HasBlockquote *bool   `json:"hasBlockquote,omitempty"`
	HasLink      *bool    `json:"hasLink,omitempty"`
	MaxTime      *int     `json:"maxTime,omitempty"`
}

// AssertionResult is the outcome of a single assertion check.
type AssertionResult struct {
	Name    string `json:"name"`
	Passed  bool   `json:"passed"`
	Message string `json:"message"`
}

// RunAssertions checks a response against all defined assertions.
// text is the raw model response text. tokens is the token count.
// elapsedMs is the response time in milliseconds.
func RunAssertions(text string, tokens int, elapsedMs int64, a Assertions) []AssertionResult {
	var results []AssertionResult
	lower := strings.ToLower(text)

	// contains
	for _, word := range a.Contains {
		found := strings.Contains(lower, strings.ToLower(word))
		results = append(results, AssertionResult{
			Name:    fmt.Sprintf("contains(%s)", word),
			Passed:  found,
			Message: boolMsg(found, "present", "missing"),
		})
	}

	// excludes
	for _, word := range a.Excludes {
		found := strings.Contains(lower, strings.ToLower(word))
		results = append(results, AssertionResult{
			Name:    fmt.Sprintf("excludes(%s)", word),
			Passed:  !found,
			Message: boolMsg(!found, "absent", "found — should be absent"),
		})
	}

	// minTokens
	if a.MinTokens != nil {
		ok := tokens >= *a.MinTokens || tokens == 0
		results = append(results, AssertionResult{
			Name:    fmt.Sprintf("minTokens(%d)", *a.MinTokens),
			Passed:  ok,
			Message: fmt.Sprintf("got %d", tokens),
		})
	}

	// maxTokens
	if a.MaxTokens != nil {
		ok := tokens <= *a.MaxTokens || tokens == 0
		results = append(results, AssertionResult{
			Name:    fmt.Sprintf("maxTokens(%d)", *a.MaxTokens),
			Passed:  ok,
			Message: fmt.Sprintf("got %d", tokens),
		})
	}

	// hasCodeBlock — check for markdown fenced code blocks
	if a.HasCodeBlock != nil {
		found := strings.Contains(text, "```")
		results = append(results, AssertionResult{
			Name:    "hasCodeBlock",
			Passed:  found == *a.HasCodeBlock,
			Message: boolMsg(found, "found", "not found"),
		})
	}

	// hasBold — check for **text** or __text__
	if a.HasBold != nil {
		found := boldPattern.MatchString(text)
		results = append(results, AssertionResult{
			Name:    "hasBold",
			Passed:  found == *a.HasBold,
			Message: boolMsg(found, "found", "not found"),
		})
	}

	// hasHeading — check for # heading lines
	if a.HasHeading != nil {
		found := headingPattern.MatchString(text)
		results = append(results, AssertionResult{
			Name:    "hasHeading",
			Passed:  found == *a.HasHeading,
			Message: boolMsg(found, "found", "not found"),
		})
	}

	// hasInlineCode — check for `code` but not ```
	if a.HasInlineCode != nil {
		found := inlineCodePattern.MatchString(text)
		results = append(results, AssertionResult{
			Name:    "hasInlineCode",
			Passed:  found == *a.HasInlineCode,
			Message: boolMsg(found, "found", "not found"),
		})
	}

	// hasList — check for - item or * item or 1. item
	if a.HasList != nil {
		found := listPattern.MatchString(text)
		results = append(results, AssertionResult{
			Name:    "hasList",
			Passed:  found == *a.HasList,
			Message: boolMsg(found, "found", "not found"),
		})
	}

	// hasTable — check for markdown table (| col | col |)
	if a.HasTable != nil {
		found := tablePattern.MatchString(text)
		results = append(results, AssertionResult{
			Name:    "hasTable",
			Passed:  found == *a.HasTable,
			Message: boolMsg(found, "found", "not found"),
		})
	}

	// hasBlockquote — check for > text
	if a.HasBlockquote != nil {
		found := blockquotePattern.MatchString(text)
		results = append(results, AssertionResult{
			Name:    "hasBlockquote",
			Passed:  found == *a.HasBlockquote,
			Message: boolMsg(found, "found", "not found"),
		})
	}

	// hasLink — check for [text](url) or http(s)://
	if a.HasLink != nil {
		found := linkPattern.MatchString(text)
		results = append(results, AssertionResult{
			Name:    "hasLink",
			Passed:  found == *a.HasLink,
			Message: boolMsg(found, "found", "not found"),
		})
	}

	// maxTime
	if a.MaxTime != nil {
		ok := elapsedMs <= int64(*a.MaxTime)
		results = append(results, AssertionResult{
			Name:    fmt.Sprintf("maxTime(%dms)", *a.MaxTime),
			Passed:  ok,
			Message: fmt.Sprintf("took %dms", elapsedMs),
		})
	}

	return results
}

// Markdown-based regex patterns (since Go evaluator reads raw text, not HTML).
var (
	boldPattern       = regexp.MustCompile(`\*\*[^*]+\*\*|__[^_]+__`)
	headingPattern    = regexp.MustCompile(`(?m)^#{1,6}\s+\S`)
	inlineCodePattern = regexp.MustCompile("`[^`\n]+`")
	listPattern       = regexp.MustCompile(`(?m)^[\t ]*[-*•]\s+\S|(?m)^\d+\.\s+\S`)
	tablePattern      = regexp.MustCompile(`(?m)^\|.+\|`)
	blockquotePattern = regexp.MustCompile(`(?m)^>\s+\S`)
	linkPattern       = regexp.MustCompile(`\[[^\]]+\]\([^)]+\)|https?://\S+`)
)

func boolMsg(val bool, onTrue, onFalse string) string {
	if val {
		return onTrue
	}
	return onFalse
}
