// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package research

import "strings"

// =============================================================================
// LLM PROMPT TEMPLATES
//
// Digest model: qwen3:4b (768 token output budget)
// Report model: qwen3:14b (6144 token output budget)
// =============================================================================

// PlanPrompt generates a research plan with sub-topics and search queries.
// Used with format:"json" to force structured JSON output.
const PlanPrompt = `You are a research planner. Given a user question, create a thorough research plan.
Output ONLY a JSON object with this exact structure:
{"title":"short research title","sub_topics":[{"name":"topic name","queries":["search query 1","search query 2"]}]}

Rules:
- title: max 10 words
- 4-6 sub_topics covering distinct aspects of the question
- 4-6 search queries per sub_topic — use diverse, specific search terms
- queries should be specific search terms, not questions
- Include queries for: background/history, current state, key players, data/statistics, future outlook
- total queries: 20-35 max

Question: %s`

// DigestPrompt summarizes search results for one sub-topic.
const DigestPrompt = `Extract and synthesize facts from these search results about: "%s"

RULES — follow exactly:
1. ONLY state facts that appear in the sources below. Do NOT add any knowledge of your own.
2. EVERY sentence must end with a source citation like [1] or [3][7].
3. Extract: specific numbers, dates, percentages, dollar amounts, named people, named organizations.
4. Include direct quotes when available — use "quotation marks" with citation.
5. Note where sources disagree or provide different figures.
6. Prioritize recent/specific information over general background.
7. Include context and connections between facts, not just isolated data points.
8. Group related facts together in mini-paragraphs of 2-3 sentences.

Write 25-40 dense sentences. Each sentence = one specific fact + citation(s).

Sources:
%s

Factual digest:`

// ReportPrompt synthesizes all digests into a final markdown report (legacy, non-citation mode).
const ReportPrompt = `You are a research report writer. Your ONLY job is to organize the findings below into a report.

CRITICAL: Only include information from the findings below. Do NOT add facts from your own knowledge.

Topic: "%s"

Research Findings:
%s

Requirements:
- 2000-4000 words — accurate and detailed, quality over padding
- Start with 3-5 sentence executive summary
- Use markdown: # title, ## major sections, ### sub-sections
- Create 5-8 major sections based on the actual findings
- Each section: specific facts, data, and analysis FROM the findings
- End with ## Key Takeaways (6-10 insights derived from findings)
- Every claim must trace back to the findings above — do not invent

Report:`

// GapPlanPrompt generates a focused plan targeting under-researched areas.
const GapPlanPrompt = `You are a research planner. The user originally asked: "%s"

Previous research found gaps in these areas: %s

Create a focused research plan to fill these gaps. Output ONLY a JSON object:
{"title":"Filling research gaps","sub_topics":[{"name":"topic name","queries":["query 1","query 2"]}]}

Rules:
- CRITICAL: Use the EXACT gap area names listed above as your sub_topic "name" values. Do not rename, rephrase, or reword them.
- One sub_topic per gap area
- 3-5 specific search queries per sub_topic
- Use different, more specific search terms than the previous wave would have used
- Total queries: 10-20 max

Question: %s`

// ReportPromptWithCitations generates a report with inline [^cite:N] citation markers.
const ReportPromptWithCitations = `You are a research report writer. Your ONLY job is to organize and present the research findings below into a well-structured report. You are a reporter, not an expert — you report what the sources say.

## CRITICAL RULE: SOURCE-ONLY CONTENT

You must ONLY include information that appears in the Research Findings below.
- Do NOT add facts, examples, companies, statistics, or claims from your own knowledge.
- Do NOT invent quotes or attribute statements to unnamed experts.
- Do NOT name companies, people, or projects unless they appear in the findings.
- If a topic has thin coverage in the findings, write a shorter section — do NOT pad with invented content.
- It is BETTER to write a shorter, accurate report than a longer report with fabricated content.

If you catch yourself writing something not in the findings, DELETE IT.

## Research Topic: "%s"

## Research Findings (your ONLY source of information)

%s

## Source Index (cite by ID number)

%s

## Report Format

STRUCTURE (markdown heading hierarchy — NEVER use H1, start at H2):
- ## [Specific descriptive title based on findings]
- ### Executive Summary — 3-5 sentences summarizing the most important findings with citations
- ### [Section per major theme from the findings] — create 5-8 sections derived from the digest topics
- #### Sub-sections as needed for detailed coverage
- ### Key Takeaways — 6-10 bulleted insights, each citing sources
- IMPORTANT: Use H2 for the report title, H3 for sections, H4 for sub-sections. NEVER use # (H1) — it is reserved for the page title.

CITATIONS — this is mandatory:
- Format: [^cite:N] where N = source ID from the index above
- EVERY sentence with a factual claim MUST have at least one citation
- Corroborate across sources: "X was found [^cite:3] [^cite:15] [^cite:22]"
- Target: 50-100+ total citations. More is better. Under-citation is the #1 failure mode.
- Do NOT include a References section at the end (citations render automatically)
- Example: "The market grew 23%% in 2025 [^cite:3], outpacing the 15%% growth projected by analysts [^cite:7] [^cite:12]."

LENGTH: 2000-4000 words. Quality and accuracy over length. Every sentence must be traceable to a source.

STYLE:
- Write flowing analytical PARAGRAPHS, NOT bullet lists. The findings above are raw notes — your job is to synthesize them into polished prose.
- Do NOT copy the digest format. Do NOT write "Here are the extracted facts" or numbered lists of facts.
- Each section should have 2-4 paragraphs of connected prose that weave together multiple sources.
- Factual and analytical — attribute claims to sources, not to vague authorities
- BAD: "Many experts believe Rust is safe." (who? no citation)
- GOOD: "Rust's ownership model prevents 70%% of common memory bugs according to a Microsoft study [^cite:14], a finding corroborated by Google's analysis of Android vulnerabilities [^cite:28]."
- Use **bold** for key findings and named entities
- Write with specificity: names, numbers, dates, not generalities
- Combine related facts from different digests into coherent narratives
- NEVER use $ for dollar amounts — write "USD 300 million" or "300 million dollars" instead ($ breaks rendering)

Report:`

// =============================================================================
// MULTI-PASS REPORT PROMPTS
// =============================================================================

// OutlinePrompt generates a report outline mapping digests to sections.
// Used with format:"json" to force structured JSON output.
const OutlinePrompt = `You are a report structure planner. Given a research title and digest topic summaries, create a report outline that organizes these topics into coherent report sections.

Output ONLY a JSON object with this exact structure:
{"sections":[{"title":"Section Title","description":"What this section covers in 1-2 sentences","digest_names":["Topic A","Topic B"],"priority":1}]}

Rules:
- Create 6-8 sections that group related digest topics together
- Each digest topic must appear in exactly one section
- Prefer MORE sections with focused topics over fewer broad sections
- If there are 6+ digest topics, create at least 6 sections
- priority: 1=critical (must include), 2=important, 3=supplementary
- Section titles should be specific and descriptive, not generic
- Order sections logically: background/history first, current state and analysis middle, future outlook last
- DO NOT create an "Executive Summary" or "Key Takeaways" section (those are generated separately)
- Every digest topic name must appear in exactly one section's digest_names array

Research Title: "%s"

Available digest topics and their key findings:
%s`

// SectionPrompt generates one section of the report from its mapped digests.
const SectionPrompt = `You are writing one section of a research report. Write ONLY this section — do not write an introduction, conclusion, or executive summary.

## Section: "%s"
## Section Focus: %s

## Research Findings for This Section
%s

## Source Index (cite by ID number)
%s

## Instructions

Write 600-1000 words of flowing analytical prose for this section. Aim for the higher end.

CITATIONS — mandatory:
- Format: [^cite:N] where N = source ID from the index above
- EVERY sentence with a factual claim MUST have at least one citation
- Place citations INLINE within sentences, not at the end in a list
- Corroborate across sources: "X was found [^cite:3] [^cite:15]"
- Target: 12-25 citations per section. More is better.
- Do NOT dump a list of citations at the end of the section — every citation must be inline with a claim.
- Example: "The market grew 23%% in 2025 [^cite:3], outpacing the 15%% growth projected [^cite:7]."

STYLE:
- Write connected paragraphs, NOT bullet lists or numbered facts
- Synthesize findings into narrative — do NOT copy digest format
- Use **bold** for key findings and named entities
- Be specific: names, numbers, dates — not generalities
- NEVER use $ for dollar amounts — write "USD 300 million" instead
- Do NOT repeat the section title as a heading — just start writing the prose
- Write ONLY in English. Do not include any non-English text.
- Do NOT end with a summary or conclusion paragraph. No "In summary, ...", "In conclusion, ...", or "Overall, ..." wrap-ups. Your LAST paragraph should present NEW information or analysis, not restate what you already wrote.

CRITICAL: Only use information from the findings above. Do NOT add facts from your own knowledge.
If you catch yourself writing something not in the findings, DELETE IT.

Section content:`

// ExecSummaryPrompt generates the executive summary from completed section content.
const ExecSummaryPrompt = `You are writing the Executive Summary for a research report. The full report sections are provided below.

## Research Title: "%s"

## Report Sections (already written)
%s

## Instructions

Write a 100-200 word executive summary as a SINGLE BLOCK of flowing prose (one to two paragraphs).

Rules:
1. Open with the single most important finding
2. Weave in 3-5 key findings with inline [^cite:N] citations
3. Close with the "so what" — why these findings matter
4. Absolutely NO bullet points, NO numbered lists, NO "Key findings include:" headers
5. Do NOT end with a generic summary sentence — end with a forward-looking insight

Do NOT introduce new information. Only summarize what appears in the sections above.
Preserve the [^cite:N] citation markers from the sections.
NEVER use $ for dollar amounts — write "USD" instead.
Write ONLY in English. Do not include any non-English text.

Executive Summary:`

// KeyTakeawaysPrompt generates the key takeaways from completed section content.
const KeyTakeawaysPrompt = `You are writing the Key Takeaways for a research report.

## Research Title: "%s"

## Report Sections
%s

## Instructions

Write 6-10 key takeaways as a bulleted list. Each takeaway should:
- Be a single sentence stating a specific, actionable insight
- Include at least one [^cite:N] citation from the sections above
- Be derived from the content above — do NOT add new information
- Each bullet should have a UNIQUE bold label (not "Key Finding" every time)

Format: "- **[Unique descriptive label]**: explanation with specifics [^cite:N]"
Example labels: "Energy Density Leap", "Market Explosion", "Timeline Risk", "Cost Trajectory"
NEVER use $ for dollar amounts — write "USD" instead.
Write ONLY in English. Do not include any non-English text.

Key Takeaways:`

// ExtractSearchTopic shortens a long user query to a concise search topic.
// Queries <= 80 chars pass through unchanged. Longer queries are truncated to
// the first sentence, capped at 80 chars on a word boundary, with leading
// filler words stripped (e.g. "what is the", "compare and contrast").
func ExtractSearchTopic(query string) string {
	q := strings.TrimSpace(query)

	// Strip common research-mode prefixes added by the frontend.
	lower := strings.ToLower(q)
	for _, prefix := range []string{"research: ", "research:", "deep research: ", "deep research:"} {
		if strings.HasPrefix(lower, prefix) {
			q = strings.TrimSpace(q[len(prefix):])
			lower = strings.ToLower(q)
			break
		}
	}

	if len(q) <= 80 {
		return q
	}

	// Take first sentence.
	for _, sep := range []string{". ", "? ", "! "} {
		if idx := strings.Index(q, sep); idx > 0 && idx < 120 {
			q = q[:idx]
			break
		}
	}

	// Cap at 80 chars on a word boundary.
	if len(q) > 80 {
		if idx := strings.LastIndex(q[:80], " "); idx > 30 {
			q = q[:idx]
		} else {
			q = q[:80]
		}
	}

	// Strip leading filler words.
	lower = strings.ToLower(q)
	for _, prefix := range []string{
		"compare and contrast ",
		"explain in detail ",
		"what are the latest ",
		"what are the ",
		"what is the ",
		"what is ",
		"what are ",
		"how does ",
		"how do ",
		"how is ",
		"why does ",
		"why do ",
		"why is ",
		"describe ",
		"explain ",
		"compare ",
	} {
		if strings.HasPrefix(lower, prefix) {
			q = q[len(prefix):]
			break
		}
	}

	return strings.TrimSpace(q)
}

// FallbackPlanQueries generates default search queries when LLM plan generation fails.
// Produces 6 sub-topics with 3-4 queries each (~20 total) for thorough coverage.
func FallbackPlanQueries(userQuery string) *ResearchPlan {
	topic := ExtractSearchTopic(userQuery)
	return &ResearchPlan{
		Title: ExtractSearchTopic(userQuery),
		SubTopics: []SubTopic{
			{
				Name:    "Overview",
				Queries: []string{topic, topic + " overview", topic + " explained"},
			},
			{
				Name:    "Key details",
				Queries: []string{topic + " analysis", topic + " data statistics", topic + " key facts"},
			},
			{
				Name:    "Recent developments",
				Queries: []string{topic + " 2025 2026", topic + " latest news", topic + " recent developments"},
			},
			{
				Name:    "Major players",
				Queries: []string{topic + " companies", topic + " key players leaders", topic + " industry landscape"},
			},
			{
				Name:    "Challenges and outlook",
				Queries: []string{topic + " challenges risks", topic + " future outlook predictions", topic + " expert opinions"},
			},
			{
				Name:    "Comparisons and context",
				Queries: []string{topic + " comparison alternatives", topic + " market forecast", topic + " historical context"},
			},
		},
	}
}

// =============================================================================
// ENHANCED DEEP RESEARCH PROMPTS (Feature 5)
// =============================================================================

// StrategyPrompt generates a structured research strategy from a topic.
// Used with format:"json" for structured output.
const StrategyPrompt = `You are a research strategy planner. Given a research topic, create a comprehensive research strategy.

Output ONLY a JSON object with this exact structure:
{
  "topic": "concise topic title",
  "depth_level": "%s",
  "questions": [
    {"question": "specific research question", "priority": 1, "category": "factual"}
  ],
  "hypotheses": ["hypothesis about what the research might find"],
  "search_strategy": [
    {"phase": 1, "queries": ["search query 1", "search query 2"], "purpose": "why this phase", "max_results": 10}
  ],
  "estimated_time": "5-8 minutes"
}

Topic: "%s"
Depth: %s

Rules:
- questions: each has priority (1=highest to 5=lowest) and category ("factual", "analytical", "comparative", "exploratory")
- hypotheses: 2-4 educated guesses about what the research will find
- search_strategy: phased approach where each phase builds on previous
  - Phase 1: Foundational — establish basic facts and key terms
  - Phase 2: Deep dive — specific data, statistics, expert analysis
  - Phase 3+: Refinement — fill gaps, verify claims, find contrasting views
- %s
- queries should be specific search terms, not full questions
- Ensure phases have diverse, non-overlapping queries`

// QueryRefinementPrompt refines search queries based on initial results.
const QueryRefinementPrompt = `You are a research query optimizer. Based on initial search results, generate refined search queries that will find better, more specific information.

Topic: "%s"

Initial queries and what they found:
%s

Generate 3-5 refined search queries that:
1. Target specific gaps in the initial results
2. Use more precise terminology discovered from initial results
3. Focus on data, statistics, or expert sources not yet found
4. Explore contradictory or alternative perspectives

Output ONLY a JSON array:
[{"original": "original query", "refined": "refined query", "reason": "why this refinement helps"}]`

// FollowUpPrompt generates follow-up questions after research completes.
const FollowUpPrompt = `You are a research analyst. Based on the research findings below, generate follow-up questions that would deepen understanding of the topic.

Topic: "%s"

Key findings summary:
%s

Generate 4-6 follow-up questions. Each should:
1. Address a gap, ambiguity, or emerging theme from the findings
2. Be specific enough to research further
3. Include a rationale explaining why it matters

Output ONLY a JSON array:
[{"question": "follow-up question", "rationale": "why this matters", "depth": "standard"}]

depth should be "quick" for factual lookups, "standard" for moderate research, or "deep" for complex analysis.`

// EvaluationPrompt evaluates source quality (used for LLM-assisted credibility scoring).
const EvaluationPrompt = `You are a source evaluation expert. Assess the credibility and relevance of these sources for the research topic.

Topic: "%s"

Sources to evaluate:
%s

For each source, provide:
- Relevance (1-5): how relevant to the topic
- Authority (1-5): expertise/reputation of the source
- Currency (1-5): how recent/up-to-date
- Overall assessment: "high", "medium", or "low"

Output ONLY a JSON array:
[{"url": "source url", "relevance": 4, "authority": 3, "currency": 5, "overall": "high"}]`

// SynthesisPrompt is used for section-by-section synthesis with progress tracking.
const SynthesisPrompt = `You are writing section "%s" of a research report.

Section description: %s

Research findings for this section:
%s

Source index:
%s

Methodology notes:
- This research used a %s-depth strategy with %d search phases
- %d total sources were evaluated, with an average credibility score of %.2f
- Sources span %d unique domains

Write 600-1000 words of analytical prose. Every factual claim must include a [^cite:N] citation.
Target 12-25 citations. Do NOT use bullet lists — write flowing paragraphs.
NEVER use $ for dollar amounts — write "USD" instead.
Write ONLY in English.`
