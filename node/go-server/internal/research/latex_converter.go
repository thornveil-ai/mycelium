// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package research

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// MarkdownToLaTeX converts a research report from markdown to LaTeX.
// Wraps the result in the RigRun preamble/postamble from latex_template.go.
func MarkdownToLaTeX(title string, markdownContent string, sources []Source, sourceCount int) string {
	dateStr := time.Now().Format("January 2, 2006")

	cleanTitle := cleanHeadingText(title)
	safeHeaderTitle := latexEscape(truncateTitle(cleanTitle, 40))
	safeTitlePage := latexEscape(cleanTitle)

	// latexPreamble has 4 format verbs: header title, page title, date, source count.
	preamble := fmt.Sprintf(latexPreamble, safeHeaderTitle, safeTitlePage, dateStr, sourceCount)
	body := convertBody(markdownContent, sources)

	return preamble + body + latexPostamble
}

// MarkdownToLaTeXEnhanced converts a research report with enhanced metadata
// (credibility scores, methodology, follow-up questions) to LaTeX.
// Feature 5: Enhanced Deep Research.
func MarkdownToLaTeXEnhanced(
	title string,
	markdownContent string,
	sources []Source,
	sourceCount int,
	strategy *ResearchStrategy,
	credibilities []SourceCredibility,
	followUps []FollowUpQuestion,
) string {
	dateStr := time.Now().Format("January 2, 2006")

	cleanTitle := cleanHeadingText(title)
	safeHeaderTitle := latexEscape(truncateTitle(cleanTitle, 40))
	safeTitlePage := latexEscape(cleanTitle)

	preamble := fmt.Sprintf(latexPreamble, safeHeaderTitle, safeTitlePage, dateStr, sourceCount)

	var body strings.Builder

	// Methodology section (after TOC, before main content).
	if strategy != nil {
		body.WriteString(convertMethodologySection(strategy, sourceCount, credibilities))
	}

	// Credibility legend.
	if len(credibilities) > 0 {
		body.WriteString(convertCredibilityLegend(credibilities))
	}

	// Main report content.
	body.WriteString(convertBody(markdownContent, sources))

	// Follow-up questions section.
	if len(followUps) > 0 {
		body.WriteString(convertFollowUpSection(followUps))
	}

	return preamble + body.String() + latexPostamble
}

// convertMethodologySection generates LaTeX for the research methodology section.
func convertMethodologySection(strategy *ResearchStrategy, sourceCount int, credibilities []SourceCredibility) string {
	var out strings.Builder

	out.WriteString("\\section{Research Methodology}\n")
	out.WriteString("\\begin{methodbox}\n")

	out.WriteString(fmt.Sprintf("This report was generated using an automated multi-phase research strategy at \\textbf{%s} depth. ",
		latexEscape(strategy.DepthLevel)))
	out.WriteString(fmt.Sprintf("The research was organized into \\textbf{%d search phases} targeting \\textbf{%d research questions}. ",
		len(strategy.SearchStrategy), len(strategy.Questions)))
	out.WriteString(fmt.Sprintf("A total of \\textbf{%d sources} were analyzed and evaluated for credibility.\n\n",
		sourceCount))

	// Research questions summary.
	if len(strategy.Questions) > 0 {
		out.WriteString("\\textbf{Key Research Questions:}\n")
		out.WriteString("\\begin{itemize}\n")
		limit := 6
		if len(strategy.Questions) < limit {
			limit = len(strategy.Questions)
		}
		for _, q := range strategy.Questions[:limit] {
			out.WriteString(fmt.Sprintf("  \\item %s \\textit{(%s, priority %d)}\n",
				latexEscape(q.Question), latexEscape(q.Category), q.Priority))
		}
		out.WriteString("\\end{itemize}\n\n")
	}

	// Search phases summary.
	if len(strategy.SearchStrategy) > 0 {
		out.WriteString("\\textbf{Search Phases:}\n")
		out.WriteString("\\begin{enumerate}\n")
		for _, phase := range strategy.SearchStrategy {
			out.WriteString(fmt.Sprintf("  \\item \\textbf{Phase %d}: %s (%d queries)\n",
				phase.Phase, latexEscape(phase.Purpose), len(phase.Queries)))
		}
		out.WriteString("\\end{enumerate}\n")
	}

	// Credibility stats if available.
	if len(credibilities) > 0 {
		summary := SummarizeCredibility(credibilities)
		out.WriteString(fmt.Sprintf("\n\\textbf{Source Credibility:} Average score %.2f --- ", summary.AvgScore))
		out.WriteString(fmt.Sprintf("%d high-credibility, %d medium, %d low sources.\n",
			summary.HighCount, summary.MedCount, summary.LowCount))
	}

	out.WriteString("\\end{methodbox}\n\n")
	return out.String()
}

// convertCredibilityLegend generates a credibility scoring legend.
func convertCredibilityLegend(credibilities []SourceCredibility) string {
	var out strings.Builder

	out.WriteString("\\begin{credlegendbox}\n")
	out.WriteString("\\textbf{Source Credibility Tiers:} ")
	out.WriteString("\\textbf{[H]} = High (gov/edu/established, score $\\geq$ 0.75) | ")
	out.WriteString("\\textbf{[M]} = Medium (major news/tech, score $\\geq$ 0.50) | ")
	out.WriteString("\\textbf{[L]} = Low (general/unknown, score < 0.50)\n")
	out.WriteString("\\end{credlegendbox}\n\n")

	return out.String()
}

// convertFollowUpSection generates LaTeX for follow-up research questions.
func convertFollowUpSection(followUps []FollowUpQuestion) string {
	var out strings.Builder

	out.WriteString("\n\\section{Suggested Follow-Up Research}\n")
	out.WriteString("\\begin{followupbox}\n")
	out.WriteString("The following questions emerged from this research and merit further investigation:\n\n")
	out.WriteString("\\begin{enumerate}\n")

	for _, fu := range followUps {
		out.WriteString(fmt.Sprintf("  \\item \\textbf{%s}\\\\\n", latexEscape(fu.Question)))
		if fu.Rationale != "" {
			out.WriteString(fmt.Sprintf("  \\textit{Rationale: %s}", latexEscape(fu.Rationale)))
		}
		if fu.Depth != "" {
			out.WriteString(fmt.Sprintf(" \\hfill \\textsc{[%s depth]}", latexEscape(fu.Depth)))
		}
		out.WriteString("\n")
	}

	out.WriteString("\\end{enumerate}\n")
	out.WriteString("\\end{followupbox}\n")

	return out.String()
}

// convertBody processes markdown content block-by-block into LaTeX.
func convertBody(md string, sources []Source) string {
	lines := strings.Split(md, "\n")
	var out strings.Builder
	inCode := false
	inList := false
	listEnv := ""  // "itemize" or "enumerate"
	inBlockquote := false
	inSpecialBox := "" // "keybox", "execbox", or ""
	specialBoxList := false
	specialBoxListEnv := ""

	for i := 0; i < len(lines); i++ {
		raw := lines[i]
		trimmed := strings.TrimSpace(raw)

		// --- Code fences ---
		if strings.HasPrefix(trimmed, "```") {
			if inCode {
				out.WriteString("\\end{lstlisting}\n")
				inCode = false
			} else {
				closeList(&out, &inList, &listEnv)
				closeBlockquote(&out, &inBlockquote)
				lang := strings.TrimSpace(strings.TrimPrefix(trimmed, "```"))
				if lang != "" {
					out.WriteString(fmt.Sprintf("\\begin{lstlisting}[language=%s]\n", lang))
				} else {
					out.WriteString("\\begin{lstlisting}\n")
				}
				inCode = true
			}
			continue
		}
		if inCode {
			out.WriteString(raw + "\n")
			continue
		}

		// --- Blank line ---
		if trimmed == "" {
			closeList(&out, &inList, &listEnv)
			closeBlockquote(&out, &inBlockquote)
			out.WriteString("\n")
			continue
		}

		// --- Horizontal rule ---
		if trimmed == "---" || trimmed == "***" || trimmed == "___" {
			closeList(&out, &inList, &listEnv)
			closeBlockquote(&out, &inBlockquote)
			out.WriteString("\\vspace{0.5em}\\noindent{\\color{rigrunteal!30}\\rule{\\textwidth}{0.3pt}}\\vspace{0.5em}\n")
			continue
		}

		// --- Blockquote ---
		if strings.HasPrefix(trimmed, "> ") {
			closeList(&out, &inList, &listEnv)
			content := strings.TrimPrefix(trimmed, "> ")
			if !inBlockquote {
				out.WriteString("\\begin{bquotebox}\n")
				inBlockquote = true
			}
			out.WriteString(inlineToLatex(content, sources) + "\n")
			continue
		}
		if inBlockquote && !strings.HasPrefix(trimmed, ">") {
			closeBlockquote(&out, &inBlockquote)
		}

		// --- Headings ---
		if h := matchHeading(trimmed); h != nil {
			closeList(&out, &inList, &listEnv)
			closeBlockquote(&out, &inBlockquote)

			// Detect special sections and wrap their content in tcolorbox
			lowerText := strings.ToLower(h.text)

			// Close any previously open special box
			if inSpecialBox != "" {
				closeSpecialBoxList(&out, &specialBoxList, &specialBoxListEnv)
				out.WriteString(fmt.Sprintf("\\end{%s}\n", inSpecialBox))
				inSpecialBox = ""
			}

			if strings.Contains(lowerText, "key takeaway") {
				out.WriteString(fmt.Sprintf("%s{%s}\n", h.cmd, latexEscape(h.text)))
				out.WriteString("\\begin{keybox}\n")
				inSpecialBox = "keybox"
				continue
			}
			if strings.Contains(lowerText, "executive summary") {
				out.WriteString(fmt.Sprintf("%s{%s}\n", h.cmd, latexEscape(h.text)))
				out.WriteString("\\begin{execbox}\n")
				inSpecialBox = "execbox"
				continue
			}

			out.WriteString(fmt.Sprintf("%s{%s}\n", h.cmd, latexEscape(h.text)))
			continue
		}

		// --- Inside special box: list items ---
		if inSpecialBox != "" {
			if strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ") {
				openSpecialBoxList(&out, &specialBoxList, &specialBoxListEnv, "itemize")
				out.WriteString(fmt.Sprintf("  \\item %s\n", inlineToLatex(trimmed[2:], sources)))
				continue
			}
			if m := reOrderedItem.FindStringSubmatch(trimmed); len(m) >= 2 {
				openSpecialBoxList(&out, &specialBoxList, &specialBoxListEnv, "enumerate")
				out.WriteString(fmt.Sprintf("  \\item %s\n", inlineToLatex(m[1], sources)))
				continue
			}
			// Regular paragraph inside special box
			closeSpecialBoxList(&out, &specialBoxList, &specialBoxListEnv)
			out.WriteString(inlineToLatex(trimmed, sources) + "\n")
			continue
		}

		// --- Markdown table ---
		if strings.Contains(trimmed, "|") && i+1 < len(lines) {
			nextTrimmed := strings.TrimSpace(lines[i+1])
			if isTableSeparator(nextTrimmed) {
				closeList(&out, &inList, &listEnv)
				closeBlockquote(&out, &inBlockquote)
				tableLines := []string{trimmed}
				i++ // skip separator line
				for i+1 < len(lines) {
					nextLine := strings.TrimSpace(lines[i+1])
					if !strings.Contains(nextLine, "|") || nextLine == "" {
						break
					}
					i++
					tableLines = append(tableLines, nextLine)
				}
				out.WriteString(convertTable(tableLines, sources))
				continue
			}
		}

		// --- Unordered list ---
		if strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ") {
			openList(&out, &inList, &listEnv, "itemize")
			out.WriteString(fmt.Sprintf("  \\item %s\n", inlineToLatex(trimmed[2:], sources)))
			continue
		}

		// --- Ordered list ---
		if m := reOrderedItem.FindStringSubmatch(trimmed); len(m) >= 2 {
			openList(&out, &inList, &listEnv, "enumerate")
			out.WriteString(fmt.Sprintf("  \\item %s\n", inlineToLatex(m[1], sources)))
			continue
		}

		// --- Regular paragraph ---
		closeList(&out, &inList, &listEnv)
		out.WriteString(inlineToLatex(trimmed, sources) + "\n")
	}

	closeList(&out, &inList, &listEnv)
	closeBlockquote(&out, &inBlockquote)
	if inSpecialBox != "" {
		closeSpecialBoxList(&out, &specialBoxList, &specialBoxListEnv)
		out.WriteString(fmt.Sprintf("\\end{%s}\n", inSpecialBox))
	}
	return out.String()
}

// heading result
type heading struct {
	cmd  string
	text string
}

func matchHeading(line string) *heading {
	if strings.HasPrefix(line, "### ") {
		return &heading{cmd: `\subsubsection`, text: cleanHeadingText(strings.TrimPrefix(line, "### "))}
	}
	if strings.HasPrefix(line, "## ") {
		return &heading{cmd: `\subsection`, text: cleanHeadingText(strings.TrimPrefix(line, "## "))}
	}
	if strings.HasPrefix(line, "# ") {
		return &heading{cmd: `\section`, text: cleanHeadingText(strings.TrimPrefix(line, "# "))}
	}
	return nil
}

// cleanHeadingText strips inline markdown formatting from heading text.
// Headings are already styled (bold, colored, sized) by LaTeX section commands,
// so markdown bold/italic markers should be removed rather than converted.
func cleanHeadingText(s string) string {
	s = strings.ReplaceAll(s, "**", "")
	s = strings.ReplaceAll(s, "__", "")
	return strings.TrimSpace(s)
}

func openList(out *strings.Builder, inList *bool, env *string, want string) {
	if *inList && *env != want {
		out.WriteString(fmt.Sprintf("\\end{%s}\n", *env))
		*inList = false
	}
	if !*inList {
		out.WriteString(fmt.Sprintf("\\begin{%s}\n", want))
		*inList = true
		*env = want
	}
}

func closeList(out *strings.Builder, inList *bool, env *string) {
	if *inList {
		out.WriteString(fmt.Sprintf("\\end{%s}\n", *env))
		*inList = false
		*env = ""
	}
}

func closeBlockquote(out *strings.Builder, inBlockquote *bool) {
	if *inBlockquote {
		out.WriteString("\\end{bquotebox}\n")
		*inBlockquote = false
	}
}

func openSpecialBoxList(out *strings.Builder, inList *bool, env *string, want string) {
	if *inList && *env != want {
		out.WriteString(fmt.Sprintf("\\end{%s}\n", *env))
		*inList = false
	}
	if !*inList {
		out.WriteString(fmt.Sprintf("\\begin{%s}\n", want))
		*inList = true
		*env = want
	}
}

func closeSpecialBoxList(out *strings.Builder, inList *bool, env *string) {
	if *inList {
		out.WriteString(fmt.Sprintf("\\end{%s}\n", *env))
		*inList = false
		*env = ""
	}
}

// =============================================================================
// TABLE CONVERSION
// =============================================================================

var reTableSep = regexp.MustCompile(`^[\s|:-]+$`)

func isTableSeparator(line string) bool {
	if !strings.Contains(line, "|") || !strings.Contains(line, "-") {
		return false
	}
	return reTableSep.MatchString(line)
}

func parseTableCells(line string) []string {
	// Strip leading/trailing pipes and split
	line = strings.TrimSpace(line)
	if strings.HasPrefix(line, "|") {
		line = line[1:]
	}
	if strings.HasSuffix(line, "|") {
		line = line[:len(line)-1]
	}
	cells := strings.Split(line, "|")
	for i := range cells {
		cells[i] = strings.TrimSpace(cells[i])
	}
	return cells
}

func convertTable(tableLines []string, sources []Source) string {
	if len(tableLines) < 1 {
		return ""
	}

	headerCells := parseTableCells(tableLines[0])
	numCols := len(headerCells)
	if numCols == 0 {
		return ""
	}

	var out strings.Builder

	// Build column spec: left-aligned with tabularx for flexible widths
	colSpec := strings.Repeat("X", numCols)

	out.WriteString("\\vspace{0.5em}\n")
	out.WriteString(fmt.Sprintf("\\begin{tabularx}{\\textwidth}{%s}\n", colSpec))
	out.WriteString("\\toprule\n")

	// Header row (bold, teal background)
	out.WriteString("\\rowcolor{rigruntablehead}\n")
	for j, cell := range headerCells {
		if j > 0 {
			out.WriteString(" & ")
		}
		out.WriteString(fmt.Sprintf("\\textbf{\\sffamily\\small %s}", inlineToLatex(cell, sources)))
	}
	out.WriteString(" \\\\\n")
	out.WriteString("\\midrule\n")

	// Data rows with alternating colors
	for k, row := range tableLines[1:] {
		cells := parseTableCells(row)
		if k%2 == 0 {
			out.WriteString("\\rowcolor{rigruntablerow}\n")
		}
		for j := 0; j < numCols; j++ {
			if j > 0 {
				out.WriteString(" & ")
			}
			if j < len(cells) {
				out.WriteString(fmt.Sprintf("\\small %s", inlineToLatex(cells[j], sources)))
			}
		}
		out.WriteString(" \\\\\n")
	}

	out.WriteString("\\bottomrule\n")
	out.WriteString("\\end{tabularx}\n")
	out.WriteString("\\vspace{0.5em}\n")

	return out.String()
}

// =============================================================================
// INLINE MARKDOWN → LATEX
//
// Uses a placeholder approach to avoid double-escaping:
//   1. Replace markdown patterns with unique placeholders
//   2. Escape the remaining text for LaTeX
//   3. Swap placeholders back in with LaTeX commands
// =============================================================================

var (
	reCite        = regexp.MustCompile(`\[\^cite:(\d+)\]`)
	reBoldMD      = regexp.MustCompile(`\*\*(.+?)\*\*`)
	reItalicMD    = regexp.MustCompile(`(?:^|[^*])\*([^*]+?)\*(?:[^*]|$)`)
	reItalicUnd   = regexp.MustCompile(`(?:^|[^_])_([^_]+?)_(?:[^_]|$)`)
	reCodeInline  = regexp.MustCompile("`([^`]+)`")
	reLinkMD      = regexp.MustCompile(`\[([^\]]+)\]\(([^)]+)\)`)
	reOrderedItem = regexp.MustCompile(`^\d+\.\s+(.*)`)
)

// inlineToLatex converts a single line of inline markdown to LaTeX.
func inlineToLatex(text string, sources []Source) string {
	placeholders := map[string]string{}
	counter := 0

	ph := func(latex string) string {
		key := fmt.Sprintf("\x00PH%d\x00", counter)
		counter++
		placeholders[key] = latex
		return key
	}

	// 1. Citations [^cite:N] → footnote (must be before link detection)
	//
	// Footnotes use "Title (domain.com)" format instead of full URLs because
	// LaTeX's \url{} inside \footnote{} is fragile: TeX scans the footnote
	// argument with normal catcodes where % is "comment", which silently eats
	// any percent-encoded characters (%7B, %20, etc.) and their closing braces.
	// Domain-only format is also cleaner for print/PDF output.
	text = reCite.ReplaceAllStringFunc(text, func(m string) string {
		sub := reCite.FindStringSubmatch(m)
		if len(sub) < 2 {
			return m
		}
		id := sub[1]
		for _, s := range sources {
			if fmt.Sprintf("%d", s.ID) == id {
				domain := s.Domain
				if domain == "" {
					domain = "source"
				}
				return ph(fmt.Sprintf(`\footnote{%s (\texttt{%s})}`, latexEscape(s.Title), latexEscape(domain)))
			}
		}
		return ph(fmt.Sprintf(`\textsuperscript{[%s]}`, id))
	})

	// 2. Links [text](url) — use sanitizeURL for \href which is NOT inside \footnote
	text = reLinkMD.ReplaceAllStringFunc(text, func(m string) string {
		sub := reLinkMD.FindStringSubmatch(m)
		if len(sub) < 3 {
			return m
		}
		return ph(fmt.Sprintf(`\href{%s}{%s}`, sanitizeURL(sub[2]), latexEscape(sub[1])))
	})

	// 3. Inline code `code`
	text = reCodeInline.ReplaceAllStringFunc(text, func(m string) string {
		sub := reCodeInline.FindStringSubmatch(m)
		if len(sub) < 2 {
			return m
		}
		return ph(fmt.Sprintf(`\texttt{%s}`, latexEscape(sub[1])))
	})

	// 4. Bold **text**
	text = reBoldMD.ReplaceAllStringFunc(text, func(m string) string {
		sub := reBoldMD.FindStringSubmatch(m)
		if len(sub) < 2 {
			return m
		}
		return ph(fmt.Sprintf(`\textbf{%s}`, latexEscape(sub[1])))
	})

	// 5. Italic *text* and _text_ (after bold to avoid conflicts)
	text = reItalicMD.ReplaceAllStringFunc(text, func(m string) string {
		sub := reItalicMD.FindStringSubmatch(m)
		if len(sub) < 2 {
			return m
		}
		// Preserve surrounding characters (the regex captures them)
		prefix := ""
		suffix := ""
		if len(m) > 0 && m[0] != '*' {
			prefix = string(m[0])
		}
		if len(m) > 0 && m[len(m)-1] != '*' {
			suffix = string(m[len(m)-1])
		}
		return prefix + ph(fmt.Sprintf(`\textit{%s}`, latexEscape(sub[1]))) + suffix
	})

	// 6. Escape all remaining text (placeholders use \x00 which won't be in text).
	text = latexEscape(text)

	// 7. Swap placeholders back in.
	for key, val := range placeholders {
		text = strings.ReplaceAll(text, latexEscape(key), val)
		// Also try raw key in case escape didn't touch \x00.
		text = strings.ReplaceAll(text, key, val)
	}

	return text
}

// latexEscape escapes LaTeX special characters in plain text.
func latexEscape(s string) string {
	// Order matters: backslash first, but use placeholder to avoid double-escaping
	// the braces in \textbackslash{}.
	const bslashPH = "\x02BSLASH\x02"
	s = strings.ReplaceAll(s, `\`, bslashPH)
	s = strings.ReplaceAll(s, `&`, `\&`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	s = strings.ReplaceAll(s, `$`, `\$`)
	s = strings.ReplaceAll(s, `#`, `\#`)
	s = strings.ReplaceAll(s, `_`, `\_`)
	s = strings.ReplaceAll(s, `{`, `\{`)
	s = strings.ReplaceAll(s, `}`, `\}`)
	s = strings.ReplaceAll(s, `~`, `\textasciitilde{}`)
	s = strings.ReplaceAll(s, `^`, `\textasciicircum{}`)
	// Now swap in the real backslash command (braces won't be double-escaped).
	s = strings.ReplaceAll(s, bslashPH, `\textbackslash{}`)

	// Replace Unicode characters that pdflatex can't render even with inputenc[utf8].
	// These are outside the T1 encoding range.
	s = strings.ReplaceAll(s, "\u2212", "-")   // − (Unicode minus) → ASCII hyphen
	s = strings.ReplaceAll(s, "\u2013", "--")  // – (en dash)
	s = strings.ReplaceAll(s, "\u2014", "---") // — (em dash)
	s = strings.ReplaceAll(s, "\u2018", "`")   // ' (left single quote)
	s = strings.ReplaceAll(s, "\u2019", "'")   // ' (right single quote)
	s = strings.ReplaceAll(s, "\u201C", "``")  // " (left double quote)
	s = strings.ReplaceAll(s, "\u201D", "''")  // " (right double quote)
	s = strings.ReplaceAll(s, "\u2026", "...")  // … (ellipsis)
	s = strings.ReplaceAll(s, "\u00A0", " ")   // non-breaking space
	s = strings.ReplaceAll(s, "\u2022", "-")   // • (bullet) → hyphen
	s = strings.ReplaceAll(s, "\u2192", "->")  // → (right arrow)
	s = strings.ReplaceAll(s, "\u2190", "<-")  // ← (left arrow)

	// Greek letters → LaTeX math mode.
	// These replacements are AFTER special-char escaping so the $ and \ won't be double-escaped.
	s = strings.ReplaceAll(s, "\u03B1", "$\\alpha$")     // α
	s = strings.ReplaceAll(s, "\u03B2", "$\\beta$")      // β
	s = strings.ReplaceAll(s, "\u03B3", "$\\gamma$")     // γ
	s = strings.ReplaceAll(s, "\u03B4", "$\\delta$")     // δ
	s = strings.ReplaceAll(s, "\u03B5", "$\\epsilon$")   // ε
	s = strings.ReplaceAll(s, "\u03B6", "$\\zeta$")      // ζ
	s = strings.ReplaceAll(s, "\u03B7", "$\\eta$")       // η
	s = strings.ReplaceAll(s, "\u03B8", "$\\theta$")     // θ
	s = strings.ReplaceAll(s, "\u03BA", "$\\kappa$")     // κ
	s = strings.ReplaceAll(s, "\u03BB", "$\\lambda$")    // λ
	s = strings.ReplaceAll(s, "\u03BC", "$\\mu$")        // μ
	s = strings.ReplaceAll(s, "\u03C0", "$\\pi$")        // π
	s = strings.ReplaceAll(s, "\u03C3", "$\\sigma$")     // σ
	s = strings.ReplaceAll(s, "\u03C9", "$\\omega$")     // ω
	s = strings.ReplaceAll(s, "\u0394", "$\\Delta$")     // Δ
	s = strings.ReplaceAll(s, "\u03A3", "$\\Sigma$")     // Σ
	s = strings.ReplaceAll(s, "\u03A9", "$\\Omega$")     // Ω

	// Math/science symbols → LaTeX math mode.
	s = strings.ReplaceAll(s, "\u2265", "$\\geq$")       // ≥
	s = strings.ReplaceAll(s, "\u2264", "$\\leq$")       // ≤
	s = strings.ReplaceAll(s, "\u00B1", "$\\pm$")        // ±
	s = strings.ReplaceAll(s, "\u00D7", "$\\times$")     // ×
	s = strings.ReplaceAll(s, "\u00F7", "$\\div$")       // ÷
	s = strings.ReplaceAll(s, "\u2248", "$\\approx$")    // ≈
	s = strings.ReplaceAll(s, "\u2260", "$\\neq$")       // ≠
	s = strings.ReplaceAll(s, "\u221E", "$\\infty$")     // ∞
	s = strings.ReplaceAll(s, "\u00B0", "$^{\\circ}$")   // °

	// Superscript/subscript Unicode characters → LaTeX math.
	s = strings.ReplaceAll(s, "\u2070", "$^{0}$")   // ⁰
	s = strings.ReplaceAll(s, "\u00B9", "$^{1}$")   // ¹
	s = strings.ReplaceAll(s, "\u00B2", "$^{2}$")   // ²
	s = strings.ReplaceAll(s, "\u00B3", "$^{3}$")   // ³
	s = strings.ReplaceAll(s, "\u2074", "$^{4}$")   // ⁴
	s = strings.ReplaceAll(s, "\u2075", "$^{5}$")   // ⁵
	s = strings.ReplaceAll(s, "\u2076", "$^{6}$")   // ⁶
	s = strings.ReplaceAll(s, "\u2077", "$^{7}$")   // ⁷
	s = strings.ReplaceAll(s, "\u2078", "$^{8}$")   // ⁸
	s = strings.ReplaceAll(s, "\u2079", "$^{9}$")   // ⁹
	s = strings.ReplaceAll(s, "\u207A", "$^{+}$")   // ⁺
	s = strings.ReplaceAll(s, "\u207B", "$^{-}$")   // ⁻
	s = strings.ReplaceAll(s, "\u207F", "$^{n}$")   // ⁿ
	s = strings.ReplaceAll(s, "\u2080", "$_{0}$")   // ₀
	s = strings.ReplaceAll(s, "\u2081", "$_{1}$")   // ₁
	s = strings.ReplaceAll(s, "\u2082", "$_{2}$")   // ₂
	s = strings.ReplaceAll(s, "\u2083", "$_{3}$")   // ₃
	s = strings.ReplaceAll(s, "\u2084", "$_{4}$")   // ₄

	// Misc symbols.
	s = strings.ReplaceAll(s, "\u2122", "\\texttrademark{}")  // ™
	s = strings.ReplaceAll(s, "\u00AE", "\\textregistered{}") // ®
	s = strings.ReplaceAll(s, "\u00A9", "\\textcopyright{}")  // ©
	s = strings.ReplaceAll(s, "\u00BD", "1/2")  // ½
	s = strings.ReplaceAll(s, "\u00BC", "1/4")  // ¼
	s = strings.ReplaceAll(s, "\u00BE", "3/4")  // ¾

	// Catch-all: strip any remaining non-ASCII characters that aren't in the
	// T1/UTF-8 range handled by inputenc. pdflatex with [utf8]{inputenc} handles
	// Latin-1 Supplement (U+00A0-U+00FF) and some Latin Extended, but anything
	// beyond that range that we haven't explicitly converted above will cause a
	// "Unicode char not set up for use with LaTeX" fatal error.
	s = stripUnsupportedUnicode(s)

	return s
}

// stripUnsupportedUnicode removes Unicode characters that pdflatex with T1 encoding
// cannot render. Characters in the Basic Latin + Latin-1 Supplement range (U+0000-U+00FF)
// are safe; anything above U+00FF that wasn't already converted to a LaTeX command by
// the explicit replacements above is silently dropped to prevent compilation failures.
func stripUnsupportedUnicode(s string) string {
	var out strings.Builder
	out.Grow(len(s))
	for _, r := range s {
		if r <= 0xFF {
			out.WriteRune(r)
		}
		// Characters > U+00FF are silently dropped. All known useful characters
		// (Greek, math symbols, arrows, etc.) have already been converted to
		// LaTeX commands by the explicit replacements above.
	}
	return out.String()
}

// sanitizeURL percent-encodes characters in a URL that break LaTeX's \url{} and \href{}.
// The \url{} command cannot handle raw { } within the URL string because they are LaTeX
// grouping delimiters. We also encode spaces. The % character is fine inside \url{}.
func sanitizeURL(u string) string {
	u = strings.ReplaceAll(u, `{`, `%7B`)
	u = strings.ReplaceAll(u, `}`, `%7D`)
	u = strings.ReplaceAll(u, ` `, `%20`)
	return u
}

// truncateTitle shortens a title for the LaTeX header.
func truncateTitle(title string, maxLen int) string {
	if len(title) <= maxLen {
		return title
	}
	return title[:maxLen-3] + "..."
}
