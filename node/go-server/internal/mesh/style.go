// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package mesh

import (
	"fmt"
	"math"
	"regexp"
	"strings"
	"sync/atomic"
	"unicode"
)

// ============================================================================
// COMPILED REGEX PATTERNS
// ============================================================================

var (
	// Hedging patterns (case-insensitive).
	reHedgeIThink           = regexp.MustCompile(`(?i)\bI think\b\s*`)
	reHedgeIBelieve         = regexp.MustCompile(`(?i)\bI believe\b\s*`)
	reHedgeItSeemsLike      = regexp.MustCompile(`(?i)\bIt seems like\b\s*`)
	reHedgePerhaps          = regexp.MustCompile(`(?i)\bPerhaps\b\s*`)
	reHedgeItsPossibleThat  = regexp.MustCompile(`(?i)\bIt'?s possible that\b\s*`)
	reHedgeNotEntirelySure  = regexp.MustCompile(`(?i)\bI'?m not entirely sure,? but\b\s*`)

	// Model preamble patterns.
	rePreambleSure        = regexp.MustCompile(`(?i)^Sure!\s*`)
	rePreambleOfCourse    = regexp.MustCompile(`(?i)^Of course!\s*`)
	rePreambleHappyToHelp = regexp.MustCompile(`(?i)^I'?d be happy to help[.!]?\s*`)
	rePreambleHeresThe    = regexp.MustCompile(`(?i)^Here'?s the answer:\s*`)

	// Markdown patterns.
	reMarkdownHeading   = regexp.MustCompile(`(?m)^#{1,6}\s+`)
	reMarkdownBold      = regexp.MustCompile(`\*\*([^*]+)\*\*`)
	reMarkdownItalic    = regexp.MustCompile(`\*([^*]+)\*`)
	reMarkdownCodeBlock = regexp.MustCompile("(?s)```[a-zA-Z]*\n?(.*?)```")
	reMarkdownInline    = regexp.MustCompile("`([^`]+)`")
	reMarkdownBullet    = regexp.MustCompile(`(?m)^[\-\*]\s+`)

	// Code detection: lines starting with def, class, or import suggest Python.
	rePythonLine = regexp.MustCompile(`(?m)^(def |class |import |from \S+ import )`)

	// Unfenced code heuristic: 4+ space indent or tab indent on consecutive lines.
	reIndentedCode = regexp.MustCompile(`(?m)^(?:    |\t).+`)

	// Sentence terminator at end of string.
	reSentenceEnd = regexp.MustCompile(`[.!?]\s*$`)

	// Sentence boundary for truncation: period/exclamation/question followed by space.
	reSentenceBoundary = regexp.MustCompile(`[.!?]\s+`)
)

// ============================================================================
// STYLE PROFILE
// ============================================================================

// StyleProfile controls how responses are normalized across models of varying
// capability and verbosity. It is the single source of truth for style rules
// that get injected into system prompts and applied post-generation.
type StyleProfile struct {
	// MaxParagraphs is the maximum paragraph count for a response.
	MaxParagraphs int `json:"max_paragraphs"`

	// MinWords is the minimum acceptable word count.
	MinWords int `json:"min_words"`

	// MaxWords is the maximum acceptable word count before truncation.
	MaxWords int `json:"max_words"`

	// UseMarkdown controls whether markdown formatting is preserved.
	UseMarkdown bool `json:"use_markdown"`

	// UseCodeBlocks controls whether fenced code blocks are used.
	UseCodeBlocks bool `json:"use_code_blocks"`

	// BulletPreference controls whether bullet lists are encouraged.
	BulletPreference bool `json:"bullet_preference"`

	// IncludeExamples controls whether code/usage examples are encouraged.
	IncludeExamples bool `json:"include_examples"`

	// HedgingLevel controls how much hedging language is permitted.
	// Valid values: "none", "low", "medium", "high".
	HedgingLevel string `json:"hedging_level"`

	// Formality controls the register of the response.
	// Valid values: "casual", "professional", "formal".
	Formality string `json:"formality"`
}

// DefaultStyleProfile returns a StyleProfile with sensible defaults for
// cross-model normalization in the Mycelium mesh.
func DefaultStyleProfile() StyleProfile {
	return StyleProfile{
		MaxParagraphs:    3,
		MinWords:         50,
		MaxWords:         200,
		UseMarkdown:      true,
		UseCodeBlocks:    true,
		BulletPreference: true,
		IncludeExamples:  true,
		HedgingLevel:     "low",
		Formality:        "professional",
	}
}

// ToSystemPromptSuffix generates style enforcement rules suitable for
// injection at the end of a system prompt. The rules instruct the model to
// conform to this profile's constraints.
func (p StyleProfile) ToSystemPromptSuffix() string {
	var b strings.Builder
	b.WriteString("\n\n--- Style Rules ---\n")

	// Paragraph and length constraints.
	b.WriteString(fmt.Sprintf("- Keep responses to %d paragraphs maximum.\n", p.MaxParagraphs))
	b.WriteString(fmt.Sprintf("- Target %d-%d words per response.\n", p.MinWords, p.MaxWords))

	// Markdown.
	if p.UseMarkdown {
		b.WriteString("- Use markdown formatting (headings, bold, bullets) where appropriate.\n")
	} else {
		b.WriteString("- Do NOT use markdown formatting. Plain text only.\n")
	}

	// Code blocks.
	if p.UseCodeBlocks {
		b.WriteString("- Use fenced code blocks with language tags for all code.\n")
	} else {
		b.WriteString("- Do NOT use code blocks. Inline code references only.\n")
	}

	// Bullets.
	if p.BulletPreference {
		b.WriteString("- Prefer bullet lists for enumerations and steps.\n")
	}

	// Examples.
	if p.IncludeExamples {
		b.WriteString("- Include brief code or usage examples when relevant.\n")
	} else {
		b.WriteString("- Omit examples unless explicitly requested.\n")
	}

	// Hedging.
	switch p.HedgingLevel {
	case "none":
		b.WriteString("- Be direct and assertive. Never use hedging language (\"I think\", \"perhaps\", etc.).\n")
	case "low":
		b.WriteString("- Minimize hedging. State facts directly; hedge only when genuinely uncertain.\n")
	case "medium":
		b.WriteString("- Moderate hedging is acceptable for uncertain claims.\n")
	case "high":
		// No constraint; allow natural hedging.
	}

	// Formality.
	switch p.Formality {
	case "casual":
		b.WriteString("- Use a casual, conversational tone.\n")
	case "professional":
		b.WriteString("- Use a professional, clear tone. Avoid slang.\n")
	case "formal":
		b.WriteString("- Use formal academic register. No contractions.\n")
	}

	return b.String()
}

// ============================================================================
// STYLE NORMALIZER
// ============================================================================

// StyleNormalizer applies post-generation text transformations to make
// responses from heterogeneous models (edge, scout, power, fortress) feel
// consistent to the end user.
type StyleNormalizer struct {
	Profile StyleProfile
}

// NewStyleNormalizer creates a normalizer with the given profile.
func NewStyleNormalizer(profile StyleProfile) *StyleNormalizer {
	return &StyleNormalizer{Profile: profile}
}

// Normalize applies all normalization passes in order. The sourceTier
// indicates which hardware tier produced the text ("edge", "scout", "power",
// "fortress") and influences which passes are applied.
func (n *StyleNormalizer) Normalize(text string, sourceTier string) string {
	text = n.normalizeMarkdown(text)
	text = n.normalizeVerbosity(text, sourceTier)
	text = n.normalizeHedging(text)
	text = n.normalizeCodeBlocks(text)
	text = n.stripModelArtifacts(text, sourceTier)
	return text
}

// normalizeMarkdown strips all markdown formatting when the profile disables it.
func (n *StyleNormalizer) normalizeMarkdown(text string) string {
	if n.Profile.UseMarkdown {
		return text
	}

	// Strip headings (## Foo → Foo).
	text = reMarkdownHeading.ReplaceAllString(text, "")

	// Bold **text** → text.
	text = reMarkdownBold.ReplaceAllString(text, "$1")

	// Italic *text* → text.
	text = reMarkdownItalic.ReplaceAllString(text, "$1")

	// Fenced code blocks ```lang\ncode\n``` → code.
	text = reMarkdownCodeBlock.ReplaceAllString(text, "$1")

	// Inline code `text` → text.
	text = reMarkdownInline.ReplaceAllString(text, "$1")

	// Bullet markers - item → item.
	text = reMarkdownBullet.ReplaceAllString(text, "")

	return text
}

// normalizeVerbosity truncates overly verbose responses from large models at a
// natural sentence boundary. Only applies when word count exceeds MaxWords*1.5
// and the source is a power or fortress tier. Terse responses are left as-is.
func (n *StyleNormalizer) normalizeVerbosity(text string, sourceTier string) string {
	if sourceTier != "power" && sourceTier != "fortress" {
		return text
	}

	words := countWords(text)
	limit := int(float64(n.Profile.MaxWords) * 1.5)
	if words <= limit {
		return text
	}

	// Walk forward to MaxWords words, then find the next sentence boundary.
	target := n.Profile.MaxWords
	wordIdx := 0
	bytePos := 0
	inWord := false

	for i, r := range text {
		if unicode.IsSpace(r) {
			if inWord {
				wordIdx++
				if wordIdx >= target {
					bytePos = i
					break
				}
			}
			inWord = false
		} else {
			inWord = true
		}
	}
	if bytePos == 0 {
		return text // safety: couldn't find position
	}

	// Search for the next sentence boundary after bytePos.
	remaining := text[bytePos:]
	loc := reSentenceBoundary.FindStringIndex(remaining)
	if loc != nil {
		// Include the terminator character (period, etc.) but not trailing space.
		cutPoint := bytePos + loc[0] + 1
		if cutPoint < len(text) {
			return strings.TrimRightFunc(text[:cutPoint], unicode.IsSpace)
		}
	}

	// No sentence boundary found; cut at bytePos and add ellipsis.
	return strings.TrimRightFunc(text[:bytePos], unicode.IsSpace) + "..."
}

// normalizeHedging removes common hedging phrases when the profile demands
// hedging level "none".
func (n *StyleNormalizer) normalizeHedging(text string) string {
	if n.Profile.HedgingLevel != "none" {
		return text
	}

	text = reHedgeNotEntirelySure.ReplaceAllString(text, "")
	text = reHedgeItsPossibleThat.ReplaceAllString(text, "")
	text = reHedgeItSeemsLike.ReplaceAllString(text, "")
	text = reHedgeIThink.ReplaceAllString(text, "")
	text = reHedgeIBelieve.ReplaceAllString(text, "")
	text = reHedgePerhaps.ReplaceAllString(text, "")

	// Clean up double-spaces left by removals.
	for strings.Contains(text, "  ") {
		text = strings.ReplaceAll(text, "  ", " ")
	}

	return text
}

// normalizeCodeBlocks detects unfenced code blocks and wraps them in fenced
// blocks when the profile enables code blocks. Auto-detects Python based on
// leading def/class/import keywords.
func (n *StyleNormalizer) normalizeCodeBlocks(text string) string {
	if !n.Profile.UseCodeBlocks {
		return text
	}

	// Already has fenced code blocks — leave it alone.
	if strings.Contains(text, "```") {
		return text
	}

	// Look for blocks of indented lines (4+ spaces or tab).
	matches := reIndentedCode.FindAllStringIndex(text, -1)
	if len(matches) == 0 {
		return text
	}

	// Merge consecutive/adjacent indented line ranges into blocks.
	type block struct{ start, end int }
	var blocks []block
	for _, m := range matches {
		if len(blocks) > 0 {
			last := &blocks[len(blocks)-1]
			// Adjacent if the gap between matches is only a newline.
			gap := text[last.end:m[0]]
			if gap == "\n" || gap == "" {
				last.end = m[1]
				continue
			}
		}
		blocks = append(blocks, block{m[0], m[1]})
	}

	// Reconstruct text with fenced blocks (process in reverse to preserve offsets).
	for i := len(blocks) - 1; i >= 0; i-- {
		b := blocks[i]
		codeContent := text[b.start:b.end]

		// Detect language.
		lang := ""
		if rePythonLine.MatchString(codeContent) {
			lang = "python"
		}

		// Dedent the code (remove common leading whitespace).
		codeContent = dedent(codeContent)

		fence := fmt.Sprintf("```%s\n%s\n```", lang, codeContent)
		text = text[:b.start] + fence + text[b.end:]
	}

	return text
}

// stripModelArtifacts removes common large-model preamble phrases and
// trailing incomplete sentences from small-model outputs.
func (n *StyleNormalizer) stripModelArtifacts(text string, sourceTier string) string {
	// Remove large-model preamble.
	text = rePreambleSure.ReplaceAllString(text, "")
	text = rePreambleOfCourse.ReplaceAllString(text, "")
	text = rePreambleHappyToHelp.ReplaceAllString(text, "")
	text = rePreambleHeresThe.ReplaceAllString(text, "")

	text = strings.TrimSpace(text)

	// Remove trailing incomplete sentences from small models (edge/scout).
	if sourceTier == "edge" || sourceTier == "scout" {
		lines := strings.Split(text, "\n")
		if len(lines) > 1 {
			lastLine := strings.TrimSpace(lines[len(lines)-1])
			if lastLine != "" && !reSentenceEnd.MatchString(lastLine) {
				// Last line doesn't end with sentence terminator — drop it.
				text = strings.TrimSpace(strings.Join(lines[:len(lines)-1], "\n"))
			}
		}
	}

	return text
}

// ============================================================================
// SEAMLESS ESCALATION
// ============================================================================

// EscalationStats holds counters for escalation decisions.
type EscalationStats struct {
	// EscalationCount is the number of times escalation was recommended.
	EscalationCount int64 `json:"escalation_count"`

	// LocalCount is the number of times local inference was sufficient.
	LocalCount int64 `json:"local_count"`

	// EscalationRate is the fraction of queries that triggered escalation.
	EscalationRate float64 `json:"escalation_rate"`
}

// SeamlessEscalation monitors token-level confidence signals to decide whether
// a local model should hand off to a more capable peer. It uses entropy over
// log-probabilities and monotonicity of entropy increases as signals.
type SeamlessEscalation struct {
	// ConfidenceThreshold is the mean entropy value above which escalation
	// is triggered. Lower values make escalation more sensitive.
	ConfidenceThreshold float64 `json:"confidence_threshold"`

	// EvalAfterTokens is the number of most recent tokens to evaluate.
	EvalAfterTokens int `json:"eval_after_tokens"`

	escalationCount atomic.Int64
	localCount      atomic.Int64
}

// NewSeamlessEscalation creates an escalation monitor with sensible defaults.
func NewSeamlessEscalation() *SeamlessEscalation {
	return &SeamlessEscalation{
		ConfidenceThreshold: 0.6,
		EvalAfterTokens:     20,
	}
}

// ShouldEscalate examines the most recent token log-probabilities and returns
// true if the local model appears to be struggling.
//
// Two signals are evaluated:
//   - Mean entropy: average of -sum(p * log(p)) over the evaluation window.
//   - Monotonicity score: fraction of consecutive token pairs where entropy
//     increased, indicating the model is getting less confident over time.
//
// Escalation triggers if meanEntropy >= ConfidenceThreshold OR monoScore > 0.8.
func (se *SeamlessEscalation) ShouldEscalate(tokenLogprobs []float64) bool {
	evalWindow := se.EvalAfterTokens
	if evalWindow <= 0 {
		evalWindow = 20
	}

	// Use only the tail of the logprob sequence.
	if len(tokenLogprobs) > evalWindow {
		tokenLogprobs = tokenLogprobs[len(tokenLogprobs)-evalWindow:]
	}

	if len(tokenLogprobs) == 0 {
		se.localCount.Add(1)
		return false
	}

	// Compute per-token entropy from log-probabilities.
	// For a single token logprob, entropy ≈ -logprob (assuming base-e).
	entropies := make([]float64, len(tokenLogprobs))
	for i, lp := range tokenLogprobs {
		// logprob is log(p), so entropy contribution is -p*log(p) = -exp(lp)*lp.
		p := math.Exp(lp)
		if p > 0 && p <= 1 {
			entropies[i] = -p * lp
		} else {
			entropies[i] = 0
		}
	}

	// Mean entropy.
	var sumEntropy float64
	for _, e := range entropies {
		sumEntropy += e
	}
	meanEntropy := sumEntropy / float64(len(entropies))

	// Monotonicity score: fraction of pairs where entropy increased.
	increases := 0
	pairs := 0
	for i := 1; i < len(entropies); i++ {
		pairs++
		if entropies[i] > entropies[i-1] {
			increases++
		}
	}
	monoScore := 0.0
	if pairs > 0 {
		monoScore = float64(increases) / float64(pairs)
	}

	// Decision.
	if meanEntropy >= se.ConfidenceThreshold || monoScore > 0.8 {
		se.escalationCount.Add(1)
		return true
	}

	se.localCount.Add(1)
	return false
}

// Stats returns the current escalation statistics. Safe for concurrent use.
func (se *SeamlessEscalation) Stats() EscalationStats {
	esc := se.escalationCount.Load()
	loc := se.localCount.Load()
	total := esc + loc
	rate := 0.0
	if total > 0 {
		rate = float64(esc) / float64(total)
	}
	return EscalationStats{
		EscalationCount: esc,
		LocalCount:      loc,
		EscalationRate:  rate,
	}
}

// ============================================================================
// DEFAULT MESH STYLE
// ============================================================================

// DefaultMeshStyle is the package-level default style profile used across the
// Mycelium mesh when no custom profile is specified.
var DefaultMeshStyle = DefaultStyleProfile()

// ============================================================================
// HELPERS
// ============================================================================

// countWords counts whitespace-delimited words in text.
func countWords(text string) int {
	return len(strings.Fields(text))
}

// dedent removes common leading whitespace from all lines in a block.
func dedent(text string) string {
	lines := strings.Split(text, "\n")
	if len(lines) == 0 {
		return text
	}

	// Find minimum indent (ignoring empty lines).
	minIndent := math.MaxInt
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		indent := 0
		for _, r := range line {
			if r == ' ' {
				indent++
			} else if r == '\t' {
				indent += 4
			} else {
				break
			}
		}
		if indent < minIndent {
			minIndent = indent
		}
	}

	if minIndent == 0 || minIndent == math.MaxInt {
		return text
	}

	// Strip minIndent characters from each line.
	var out []string
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			out = append(out, "")
			continue
		}
		stripped := 0
		cutPos := 0
		for i, r := range line {
			if stripped >= minIndent {
				cutPos = i
				break
			}
			if r == ' ' {
				stripped++
			} else if r == '\t' {
				stripped += 4
			} else {
				cutPos = i
				break
			}
			cutPos = i + 1
		}
		out = append(out, line[cutPos:])
	}

	return strings.Join(out, "\n")
}
