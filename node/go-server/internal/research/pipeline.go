// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package research

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jeranaias/mycelium/internal/config"
	"github.com/jeranaias/mycelium/internal/ollama"
)

// =============================================================================
// PIPELINE
//
// Orchestrates the multi-step research flow:
//   Phase 1: PLAN   — LLM generates research plan with sub-topics + queries
//   Phase 2: SEARCH — Parallel DuckDuckGo searches with rate limiting
//   Phase 3: DIGEST — LLM summarizes each sub-topic's results
//   Phase 4: REPORT — LLM synthesizes all digests into markdown report
// =============================================================================

// Pipeline orchestrates the multi-step research flow.
type Pipeline struct {
	OllamaURL       string       // Ollama base URL (from config.Global().Local.OllamaURL)
	PlanningModel   string       // Model for plan/gap-plan — use best available (default: "qwen3:14b")
	ReportModel     string       // Model for single-shot report fallback (default: "qwen3:14b")
	ProseModel      string       // Model for multi-pass prose generation (default: "qwen3:14b")
	DigestModel     string       // Model for digests — use fast model (default: "qwen3:4b")
	PreferredModel  string       // User's selected model — prefer this to avoid VRAM swaps
	Search          SearchConfig // Parallel search configuration
	Wave            WaveConfig   // Multi-wave configuration
	Progress        chan<- ProgressEvent
	EnableMultiWave bool         // If true, run multi-wave; otherwise legacy single-wave
	EnableMultiPass bool         // If true, use section-by-section report generation
}

// DefaultPipeline returns a pipeline with sensible defaults.
// Ollama URL is resolved from config (config.Global().Local.OllamaURL) rather
// than hardcoded. Search provider keys (BRAVE_API_KEY, SEARXNG_URL) are read
// from environment variables.
func DefaultPipeline(progress chan<- ProgressEvent) *Pipeline {
	ollamaURL := "http://127.0.0.1:11434"
	if cfg := config.Global(); cfg != nil && cfg.Local.OllamaURL != "" {
		ollamaURL = cfg.Local.OllamaURL
	}

	searchCfg := DefaultSearchConfig()
	searchCfg.BraveAPIKey = os.Getenv("BRAVE_API_KEY")
	searchCfg.SearXNGURL = os.Getenv("SEARXNG_URL")

	return &Pipeline{
		OllamaURL:       ollamaURL,
		PlanningModel:   "qwen3:14b",
		ReportModel:     "qwen3:14b",
		ProseModel:      "qwen3:14b",
		DigestModel:     "qwen3:4b",
		Search:          searchCfg,
		Wave:            DefaultWaveConfig(),
		Progress:        progress,
		EnableMultiWave: true,
		EnableMultiPass: true,
	}
}

// AdaptModelsToAvailable queries Ollama for installed models and assigns the
// best available model to each pipeline role. This is VRAM-aware: it prefers
// the user's selected model (already loaded) to avoid costly VRAM swaps.
//
// Strategy:
//  1. If PreferredModel is set and >= 4B, use it for planning/report/prose
//     (it's already in VRAM — no swap needed)
//  2. For digest, use the smallest available model to minimize VRAM pressure
//  3. If the preferred model is small (< 4B) or unset, fall back to picking
//     the best available model from installed list
//  4. Check currently loaded models via /api/ps to avoid unnecessary swaps
func (p *Pipeline) AdaptModelsToAvailable(ctx context.Context) error {
	client := ollama.NewClientWithConfig(&ollama.ClientConfig{
		BaseURL: p.OllamaURL,
	})
	models, err := client.ListModels(ctx)
	if err != nil {
		return fmt.Errorf("failed to list models: %w", err)
	}
	if len(models) == 0 {
		return fmt.Errorf("no models installed in Ollama")
	}

	// Score models for each role.
	type scoredModel struct {
		name  string
		size  int64
		sizeB int // parsed param count in billions
	}

	var available []scoredModel
	for _, m := range models {
		if strings.Contains(m.Name, "embedding") || strings.Contains(m.Name, "embed") {
			continue
		}
		sm := scoredModel{name: m.Name, size: m.Size}
		sm.sizeB = parseResearchModelSize(m.Name)
		available = append(available, sm)
	}

	if len(available) == 0 {
		return fmt.Errorf("no chat models available (only embedding models found)")
	}

	// Sort by size descending.
	sort.Slice(available, func(i, j int) bool {
		return available[i].size > available[j].size
	})

	// --- VRAM-aware model selection ---
	// If the user selected a model (PreferredModel), use it for all heavy roles.
	// This avoids VRAM swapping since it's already loaded.
	preferredSize := 0
	preferredFound := false
	if p.PreferredModel != "" {
		for _, m := range available {
			if m.name == p.PreferredModel {
				preferredSize = m.sizeB
				preferredFound = true
				break
			}
		}
	}

	var mainModel scoredModel
	if preferredFound && preferredSize >= 4 {
		// User's model is capable enough — use it for all heavy roles.
		mainModel = scoredModel{name: p.PreferredModel, sizeB: preferredSize}
		log.Printf("[research] using user's model %s (%dB) for planning/report/prose (already in VRAM)",
			p.PreferredModel, preferredSize)
	} else {
		// No preferred model or it's too small. Pick the best available,
		// but prefer what's currently loaded to avoid VRAM swaps.
		loaded := p.getLoadedModels(ctx)

		// First: try to find a loaded model that's >= 4B.
		for _, lm := range loaded {
			for _, am := range available {
				if am.name == lm && am.sizeB >= 4 {
					mainModel = am
					log.Printf("[research] using already-loaded model %s (%dB) for planning/report/prose",
						am.name, am.sizeB)
					break
				}
			}
			if mainModel.name != "" {
				break
			}
		}

		// Fallback: pick the largest thinking-capable model.
		if mainModel.name == "" {
			mainModel = available[0]
			for _, m := range available {
				isThinking := strings.Contains(m.name, "qwen3") || strings.Contains(m.name, "deepseek-r1")
				if isThinking && m.sizeB >= 4 {
					mainModel = m
					break
				}
			}
		}
	}

	// Digest: pick smallest model that isn't the main model.
	// Use the main model for digest too if we only have one model,
	// or if the smallest model is the same as the main model.
	bestForDigest := mainModel
	for i := len(available) - 1; i >= 0; i-- {
		m := available[i]
		if m.name != mainModel.name && (m.sizeB >= 1 || strings.Contains(m.name, "0.6b")) {
			bestForDigest = m
			break
		}
	}

	p.PlanningModel = mainModel.name
	p.ReportModel = mainModel.name
	p.ProseModel = mainModel.name
	p.DigestModel = bestForDigest.name

	// Disable multi-pass when it won't help:
	// 1. All roles use the same model (no benefit from model swaps)
	// 2. Planning model is small (<=7B) — multi-pass overhead > quality gain
	if p.PlanningModel == p.DigestModel {
		p.EnableMultiPass = false
		log.Printf("[research] single-model mode: %s (multi-pass disabled)", p.PlanningModel)
	} else if mainModel.sizeB > 0 && mainModel.sizeB <= 7 {
		p.EnableMultiPass = false
		log.Printf("[research] small-model mode: planning=%dB (multi-pass disabled)", mainModel.sizeB)
	}

	// For small models (<=4B), reduce wave count to minimize total LLM calls.
	if mainModel.sizeB > 0 && mainModel.sizeB <= 4 {
		p.Wave.MaxWaves = 2
		log.Printf("[research] small-model mode: reduced to %d waves", p.Wave.MaxWaves)
	}

	log.Printf("[research] adaptive models: planning=%s report=%s prose=%s digest=%s preferred=%s",
		p.PlanningModel, p.ReportModel, p.ProseModel, p.DigestModel, p.PreferredModel)

	return nil
}

// getLoadedModels queries Ollama /api/ps to find currently loaded (hot) models.
// Returns model names in order of VRAM usage (largest first).
func (p *Pipeline) getLoadedModels(ctx context.Context) []string {
	url := p.OllamaURL + "/api/ps"
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 10*1024*1024))
	if err != nil {
		return nil
	}

	var psResp struct {
		Models []struct {
			Name     string `json:"name"`
			SizeVRAM int64  `json:"size_vram"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &psResp); err != nil {
		return nil
	}

	// Sort by VRAM usage descending.
	sort.Slice(psResp.Models, func(i, j int) bool {
		return psResp.Models[i].SizeVRAM > psResp.Models[j].SizeVRAM
	})

	var names []string
	for _, m := range psResp.Models {
		names = append(names, m.Name)
	}
	return names
}

// parseResearchModelSize extracts param count in billions from model name.
// Handles both integer ("14b") and decimal ("0.6b", "1.7b") sizes.
// Returns 0 for unrecognized formats.
func parseResearchModelSize(name string) int {
	lower := strings.ToLower(name)
	parts := strings.Split(lower, ":")
	if len(parts) < 2 {
		return 0
	}
	tag := parts[len(parts)-1]
	// Handle MoE tags like "30b-a3b" or "35b-a3b"
	if idx := strings.Index(tag, "-"); idx > 0 {
		tag = tag[:idx]
	}
	if strings.HasSuffix(tag, "b") {
		sizeStr := strings.TrimSuffix(tag, "b")
		// Try integer first (most common: "8b", "14b")
		n := 0
		isInt := true
		for _, c := range sizeStr {
			if c >= '0' && c <= '9' {
				n = n*10 + int(c-'0')
			} else {
				isInt = false
				break
			}
		}
		if isInt && n > 0 {
			return n
		}
		// Try float for decimal sizes ("0.6b", "1.7b", "1.5b")
		if f, err := strconv.ParseFloat(sizeStr, 64); err == nil {
			result := int(f + 0.5) // Round: 0.6→1, 1.5→2
			if result < 1 && f > 0 {
				result = 1 // sub-1B models return 1 to avoid 0="unknown" path
			}
			return result
		}
	}
	return 0
}

// researchNumCtx returns the appropriate context window size for a research model.
// Small models (<=4B) use smaller context to avoid OOM; large models use 8192.
func researchNumCtx(model string) int {
	sizeB := parseResearchModelSize(model)
	switch {
	case sizeB >= 1 && sizeB <= 3:
		return 4096 // Tiny models: 4K context prevents OOM
	case sizeB >= 4 && sizeB <= 4:
		return 6144 // 4B models: 6K context
	default:
		return 8192 // 7B+ models: standard 8K
	}
}

// researchNumPredict returns the appropriate max generation tokens for a model.
// Small models get proportionally smaller generation budgets.
func researchNumPredict(model string, basePredict int) int {
	sizeB := parseResearchModelSize(model)
	switch {
	case sizeB >= 1 && sizeB <= 3:
		if basePredict > 1024 {
			return 1024 // Cap generation for tiny models
		}
		return basePredict
	case sizeB >= 4 && sizeB <= 4:
		if basePredict > 2048 {
			return 2048
		}
		return basePredict
	default:
		return basePredict
	}
}

// Run executes the full research pipeline and returns the final report.
func (p *Pipeline) Run(ctx context.Context, userQuery string) (*Report, error) {
	startTime := time.Now()
	researchID := fmt.Sprintf("res_%d", time.Now().UnixMilli())

	// --- Phase 0: Start ---
	p.emit(ProgressEvent{
		Phase:  "start",
		Status: "Starting research...",
		Data: StartData{
			ResearchID: researchID,
			Title:      "Researching...",
			Query:      userQuery,
		},
	})

	if p.EnableMultiWave {
		return p.runMultiWave(ctx, userQuery, startTime)
	}
	return p.runSingleWave(ctx, userQuery, startTime)
}

// runSingleWave executes the legacy single-wave pipeline (backward compat).
func (p *Pipeline) runSingleWave(ctx context.Context, userQuery string, startTime time.Time) (*Report, error) {
	// --- Phase 1: PLAN ---
	p.emit(ProgressEvent{Phase: "plan", Status: "Creating research plan..."})

	plan, err := p.generatePlan(ctx, userQuery)
	if err != nil {
		log.Printf("[research] plan generation failed, using fallback: %v", err)
		plan = FallbackPlanQueries(userQuery)
	}

	totalQ := plan.TotalQueries()
	if totalQ > p.Search.MaxQueries {
		p.trimPlan(plan)
		totalQ = plan.TotalQueries()
	}

	p.emitPlanEvent(plan, totalQ)

	// --- Phase 2: SEARCH ---
	agentSources, searchResult, err := p.runSearch(ctx, plan, startTime)
	if err != nil {
		return nil, err
	}

	// --- Phase 3: DIGEST ---
	subTopicResults := groupBySubTopic(searchResult)
	digests := p.parallelDigest(ctx, plan, subTopicResults, agentSources, startTime)

	// --- Phase 4: REPORT ---
	p.emit(ProgressEvent{Phase: "report", Status: "Writing research report..."})
	reportContent, err := p.generateReport(ctx, plan.Title, digests)
	if err != nil {
		log.Printf("[research] report generation failed, using digest concatenation: %v", err)
		reportContent = p.fallbackReport(plan.Title, digests)
	}

	allSources := collectSources(digests)
	return p.finishReport(plan.Title, reportContent, allSources, digests, plan.TotalQueries(), startTime), nil
}

// runMultiWave executes 2-3 waves of research with gap detection.
// Enhanced with research strategy planning, credibility scoring, and follow-up generation.
func (p *Pipeline) runMultiWave(ctx context.Context, userQuery string, startTime time.Time) (*Report, error) {
	var (
		waves          []ResearchWave
		allSources     []Source
		allDigests     []Digest
		sourceIDCounter = 1
		seenURLs       = make(map[string]int) // URL → source ID for deduplication
		totalQueries   int
	)

	// --- Enhanced Phase 0: Strategy Planning (Feature 5) ---
	var strategy *ResearchStrategy
	strategyErr := func() error {
		p.emit(ProgressEvent{Phase: "plan", Status: "Generating research strategy..."})
		var err error
		strategy, err = PlanResearch(ctx, userQuery, "deep", p.OllamaURL, p.PlanningModel)
		if err != nil {
			log.Printf("[research] strategy generation failed, using fallback: %v", err)
			strategy = FallbackStrategy(userQuery, "deep")
		}

		// Emit strategy event for frontend.
		p.emit(ProgressEvent{
			Phase:  "strategy",
			Status: fmt.Sprintf("Strategy: %d questions, %d phases", len(strategy.Questions), len(strategy.SearchStrategy)),
			Data: StrategyData{
				Topic:         strategy.Topic,
				DepthLevel:    strategy.DepthLevel,
				Questions:     strategy.Questions,
				Hypotheses:    strategy.Hypotheses,
				PhaseCount:    len(strategy.SearchStrategy),
				TotalQueries:  strategy.TotalQueries(),
				EstimatedTime: strategy.EstimatedTime,
			},
		})
		return nil
	}()
	_ = strategyErr

	for waveNum := 1; waveNum <= p.Wave.MaxWaves; waveNum++ {
		budget := p.Wave.QueryBudget(waveNum)
		reason := "initial"
		var gaps []string

		if waveNum > 1 {
			// Detect gaps from accumulated digests (not just the latest wave).
			accumulated := ResearchWave{Digests: allDigests}
			gaps = p.detectGaps(accumulated)
			if len(gaps) == 0 {
				log.Printf("[research] wave %d: no gaps detected, stopping", waveNum)
				break
			}
			reason = "gaps_detected"
			if waveNum >= 3 {
				reason = "refinement"
			}
		}

		// Emit wave start.
		p.emit(ProgressEvent{
			Phase:  "wave",
			Status: fmt.Sprintf("Starting Wave %d", waveNum),
			Data: WaveStartData{
				WaveNumber: waveNum,
				TotalWaves: p.Wave.MaxWaves,
				Reason:     reason,
			},
		})

		wave, err := p.executeWave(ctx, userQuery, waveNum, budget, gaps, seenURLs, &sourceIDCounter, startTime)
		if err != nil {
			if waveNum == 1 {
				return nil, fmt.Errorf("wave 1 failed: %w", err)
			}
			log.Printf("[research] wave %d failed, proceeding with existing results: %v", waveNum, err)
			break
		}

		waves = append(waves, wave)
		allDigests = mergeDigests(allDigests, wave.Digests)
		totalQueries += wave.Plan.TotalQueries()

		// Collect unique sources from this wave.
		for _, d := range wave.Digests {
			for _, s := range d.Sources {
				if _, exists := findSource(allSources, s.URL); !exists {
					allSources = append(allSources, s)
				}
			}
		}

		// Emit wave complete.
		p.emit(ProgressEvent{
			Phase:  "wave",
			Status: fmt.Sprintf("Wave %d complete: %d sources", waveNum, len(allSources)),
			Data: WaveCompleteData{
				WaveNumber:     waveNum,
				SourcesAdded:   wave.TotalSources,
				TotalSources:   len(allSources),
				ElapsedSeconds: int(time.Since(startTime).Seconds()),
			},
		})

		// Check if we should continue.
		if !p.shouldContinue(wave) {
			log.Printf("[research] wave %d: all topics covered, stopping", waveNum)
			break
		}

		// Inter-wave cooldown: let SearxNG upstream engines reset rate limits.
		log.Printf("[research] wave %d complete, cooling down 10s before next wave", waveNum)
		select {
		case <-ctx.Done():
			break
		case <-time.After(10 * time.Second):
		}
	}

	// --- Synthesize final report across all waves ---
	reportTitle := userQuery
	if len(waves) > 0 && waves[0].Plan != nil && waves[0].Plan.Title != "" {
		reportTitle = waves[0].Plan.Title
	}

	log.Printf("[research] all %d waves complete, %d sources, %d digests — starting report generation (multi_pass=%v)",
		len(waves), len(allSources), len(allDigests), p.EnableMultiPass)

	var reportContent string
	var err error

	// Unload digest model — it's no longer needed for report generation.
	p.unloadModel(p.DigestModel)

	if p.EnableMultiPass {
		// Multi-pass: outline → section-by-section → exec summary → takeaways.
		// PlanningModel is loaded for outline, then swapped for ProseModel inside.
		reportContent, err = p.generateReportMultiPass(ctx, reportTitle, allDigests, allSources, startTime)
		if err != nil {
			log.Printf("[research] multi-pass report failed, falling back to single-shot: %v", err)
			// Fall through to single-shot below.
		} else {
			// Clean up ProseModel after successful multi-pass.
			p.unloadModel(p.ProseModel)
		}
	}

	if reportContent == "" {
		// Single-shot fallback (or multi-pass not enabled).
		p.unloadModel(p.PlanningModel)
		time.Sleep(3 * time.Second)

		p.emit(ProgressEvent{Phase: "report", Status: "Writing research report..."})
		reportContent, err = p.generateReportWithCitations(ctx, reportTitle, allDigests, allSources)
		if err != nil {
			log.Printf("[research] report generation failed, using fallback: %v", err)
			reportContent = p.fallbackReport(reportTitle, allDigests)
		}
		p.unloadModel(p.ReportModel)
	}

	log.Printf("[research] report generation done, content length=%d", len(reportContent))

	// --- Enhanced Phase: Source Credibility Scoring (Feature 5) ---
	var credibilities []SourceCredibility
	if len(allSources) > 0 {
		credibilities = ScoreAllSources(allSources)
		summary := SummarizeCredibility(credibilities)

		p.emit(ProgressEvent{
			Phase:  "credibility",
			Status: fmt.Sprintf("Credibility: %d high, %d medium, %d low (avg %.2f)", summary.HighCount, summary.MedCount, summary.LowCount, summary.AvgScore),
			Data: CredibilityData{
				Sources:    credibilities,
				AvgScore:   summary.AvgScore,
				HighCount:  summary.HighCount,
				MedCount:   summary.MedCount,
				LowCount:   summary.LowCount,
				TopDomains: summary.TopDomains,
			},
		})
		log.Printf("[research] credibility scored %d sources: avg=%.2f high=%d med=%d low=%d",
			len(credibilities), summary.AvgScore, summary.HighCount, summary.MedCount, summary.LowCount)
	}

	// --- Enhanced Phase: Follow-Up Questions (Feature 5) ---
	followUps := p.generateFollowUpQuestions(ctx, reportTitle, allDigests)
	if len(followUps) > 0 {
		p.emit(ProgressEvent{
			Phase:  "followup",
			Status: fmt.Sprintf("%d follow-up questions generated", len(followUps)),
			Data: FollowUpData{
				Questions: followUps,
			},
		})
	}

	report := p.finishReport(reportTitle, reportContent, allSources, allDigests, totalQueries, startTime)
	report.Credibilities = credibilities
	report.FollowUps = followUps
	report.Strategy = strategy
	return report, nil
}

// executeWave runs one wave of research: plan → search → parallel digest.
func (p *Pipeline) executeWave(
	ctx context.Context,
	userQuery string,
	waveNum int,
	maxQueries int,
	gaps []string,
	seenURLs map[string]int,
	sourceIDCounter *int,
	startTime time.Time,
) (ResearchWave, error) {
	wave := ResearchWave{WaveNumber: waveNum}

	// --- Plan ---
	p.emit(ProgressEvent{Phase: "plan", Status: fmt.Sprintf("Wave %d: Creating plan...", waveNum)})

	var plan *ResearchPlan
	var err error

	if len(gaps) > 0 {
		plan, err = p.generateGapPlan(ctx, userQuery, gaps)
	} else {
		plan, err = p.generatePlan(ctx, userQuery)
	}

	if err != nil {
		log.Printf("[research] wave %d plan failed, using fallback: %v", waveNum, err)
		plan = FallbackPlanQueries(userQuery)
	}

	// Enforce wave query budget.
	totalQ := plan.TotalQueries()
	if totalQ > maxQueries {
		trimPlanToLimit(plan, maxQueries)
		totalQ = plan.TotalQueries()
	}

	wave.Plan = plan
	p.emitPlanEvent(plan, totalQ)

	// Unload planning model before search+digest phase.
	// The 14b planning model (~9.7 GB) stays loaded after plan generation,
	// blocking the 3b digest model from getting full GPU access.
	// Unloading here prevents VRAM contention during the digest phase.
	p.unloadModel(p.PlanningModel)

	// --- Search ---
	agentSources, searchResult, err := p.runSearch(ctx, plan, startTime)
	if err != nil {
		return wave, fmt.Errorf("search failed: %w", err)
	}
	log.Printf("[research] wave %d search done: %d batches, %d total sources", waveNum, len(searchResult.Batches), searchResult.TotalSources)

	// --- Digest (with dedup + citation IDs) ---
	subTopicResults := groupBySubTopic(searchResult)
	log.Printf("[research] wave %d starting digests for %d sub-topics", waveNum, len(plan.SubTopics))
	digests := p.parallelDigestWithIDs(ctx, plan, subTopicResults, agentSources, seenURLs, sourceIDCounter, startTime)
	log.Printf("[research] wave %d digests complete: %d digests", waveNum, len(digests))

	wave.Digests = digests
	wave.TotalSources = wave.UniqueSourceCount()
	wave.CompletedAt = time.Now()

	return wave, nil
}

// generateFollowUpQuestions generates follow-up questions after research completes.
func (p *Pipeline) generateFollowUpQuestions(ctx context.Context, topic string, digests []Digest) []FollowUpQuestion {
	if ctx.Err() != nil {
		return nil
	}

	// Build findings summary from digests.
	var findingsText strings.Builder
	for _, d := range digests {
		preview := d.Summary
		if len(preview) > 400 {
			preview = preview[:400] + "..."
		}
		findingsText.WriteString(fmt.Sprintf("- %s: %s\n", d.Name, preview))
		if findingsText.Len() > 3000 {
			break
		}
	}

	prompt := fmt.Sprintf(FollowUpPrompt, topic, findingsText.String())
	messages := []ollama.Message{
		{Role: "user", Content: prompt},
	}

	reqBody := ollama.ChatRequest{
		Model:    p.PlanningModel,
		Messages: messages,
		Stream:   false,
		Format:   "json",
		Options: &ollama.Options{
			Temperature: 0.4,
			NumPredict:  512,
			NumCtx:      researchNumCtx(p.PlanningModel),
		},
	}

	resp, err := p.ollamaChat(ctx, reqBody)
	if err != nil {
		log.Printf("[research] follow-up generation failed: %v", err)
		return nil
	}

	var followUps []FollowUpQuestion
	if err := json.Unmarshal([]byte(resp), &followUps); err != nil {
		// Try extracting JSON.
		cleaned := extractJSON(resp)
		if cleanErr := json.Unmarshal([]byte(cleaned), &followUps); cleanErr != nil {
			log.Printf("[research] follow-up parse failed: %v", err)
			return nil
		}
	}

	log.Printf("[research] generated %d follow-up questions", len(followUps))
	return followUps
}

// shouldContinue decides if another wave is needed based on source coverage.
func (p *Pipeline) shouldContinue(wave ResearchWave) bool {
	if wave.Plan == nil {
		return false
	}
	for _, d := range wave.Digests {
		if d.SourceCount < p.Wave.MinSourcesPerTopic {
			return true
		}
	}
	return false
}

// detectGaps identifies under-researched sub-topics for the next wave.
func (p *Pipeline) detectGaps(wave ResearchWave) []string {
	var gaps []string
	for _, d := range wave.Digests {
		if d.SourceCount < p.Wave.MinSourcesPerTopic {
			gaps = append(gaps, d.Name)
		}
	}
	return gaps
}

// mergeDigests merges incoming digests into existing ones by Name.
// Digests with the same Name have their summaries concatenated and sources
// combined (deduplicated by URL). New names are appended.
func mergeDigests(existing, incoming []Digest) []Digest {
	byName := make(map[string]int) // lowercase(Name) → index in result
	result := make([]Digest, len(existing))
	copy(result, existing)
	for i, d := range result {
		byName[strings.ToLower(strings.TrimSpace(d.Name))] = i
	}
	for _, d := range incoming {
		key := strings.ToLower(strings.TrimSpace(d.Name))
		if idx, ok := byName[key]; ok {
			// Merge: append summary, combine sources, update count.
			result[idx].Summary += "\n\n" + d.Summary
			for _, s := range d.Sources {
				if !hasSourceURL(result[idx].Sources, s.URL) {
					result[idx].Sources = append(result[idx].Sources, s)
				}
			}
			result[idx].SourceCount = len(result[idx].Sources)
		} else {
			byName[key] = len(result)
			result = append(result, d)
		}
	}
	return result
}

// hasSourceURL checks if a source with the given URL exists in the slice.
func hasSourceURL(sources []Source, url string) bool {
	for _, s := range sources {
		if s.URL == url {
			return true
		}
	}
	return false
}

// generateGapPlan creates a plan targeting specific gap topics.
func (p *Pipeline) generateGapPlan(ctx context.Context, originalQuery string, gaps []string) (*ResearchPlan, error) {
	gapList := strings.Join(gaps, ", ")
	prompt := fmt.Sprintf(GapPlanPrompt, originalQuery, gapList, originalQuery)

	messages := []ollama.Message{
		{Role: "user", Content: prompt},
	}

	reqBody := ollama.ChatRequest{
		Model:    p.PlanningModel,
		Messages: messages,
		Stream:   false,
		Format:   "json",
		Options: &ollama.Options{
			Temperature: 0.3,
			NumPredict:  researchNumPredict(p.PlanningModel, 768),
			NumCtx:      researchNumCtx(p.PlanningModel),
		},
	}

	resp, err := p.ollamaChat(ctx, reqBody)
	if err != nil {
		return nil, err
	}

	var plan ResearchPlan
	if err := json.Unmarshal([]byte(resp), &plan); err != nil {
		return nil, fmt.Errorf("failed to parse gap plan: %w", err)
	}

	if plan.Title == "" {
		plan.Title = "Filling research gaps"
	}

	return &plan, nil
}

// generateReportWithCitations synthesizes a final report with inline [^cite:N] markers.
func (p *Pipeline) generateReportWithCitations(ctx context.Context, title string, digests []Digest, sources []Source) (string, error) {
	// Truncate each digest summary to keep total prompt within context budget.
	// Scale the per-digest char limit based on report model size.
	maxDigestChars := 2000
	reportSizeB := parseResearchModelSize(p.ReportModel)
	if reportSizeB > 0 && reportSizeB <= 3 {
		maxDigestChars = 800 // Tiny models: tighter budget
	} else if reportSizeB >= 4 && reportSizeB <= 4 {
		maxDigestChars = 1200 // 4B models: moderate budget
	}
	var digestText strings.Builder
	for _, d := range digests {
		summary := d.Summary
		if len(summary) > maxDigestChars {
			summary = summary[:maxDigestChars] + "..."
		}
		digestText.WriteString(fmt.Sprintf("### %s\n%s\n\n", d.Name, summary))
	}

	// Build source index — cap sources to keep prompt compact.
	// Scale cap based on model context budget.
	maxSources := 40
	if reportSizeB > 0 && reportSizeB <= 3 {
		maxSources = 15
	} else if reportSizeB >= 4 && reportSizeB <= 4 {
		maxSources = 25
	}
	if len(sources) < maxSources {
		maxSources = len(sources)
	}
	var sourceText strings.Builder
	for _, s := range sources[:maxSources] {
		sourceText.WriteString(fmt.Sprintf("[%d] %s - %s (%s)\n", s.ID, s.Title, s.URL, s.Domain))
	}
	if len(sources) > maxSources {
		sourceText.WriteString(fmt.Sprintf("(... and %d additional sources)\n", len(sources)-maxSources))
	}

	prompt := fmt.Sprintf(ReportPromptWithCitations, title, digestText.String(), sourceText.String())

	messages := []ollama.Message{
		{Role: "system", Content: "You are a professional research report writer. Write a polished, analytical report in flowing PROSE paragraphs — NOT bullet lists or numbered fact dumps. Synthesize the raw findings into coherent narrative sections of 200-500 words each. Every factual claim must include a [^cite:N] citation. Target 2000-4000 words total. HEADING HIERARCHY: Use ## (H2) for the report title, ### (H3) for major sections, #### (H4) for sub-sections. NEVER use # (H1)."},
		{Role: "user", Content: prompt},
	}

	// Use the dedicated report model with model-size-aware context budget.
	// Both digest and planning models are unloaded before this call.
	numCtx := researchNumCtx(p.ReportModel)
	numPredict := researchNumPredict(p.ReportModel, 4096)
	promptLen := len(prompt)
	log.Printf("[research] report prompt: %d chars (~%d tokens), model=%s NumCtx=%d NumPredict=%d", promptLen, promptLen/4, p.ReportModel, numCtx, numPredict)

	reqBody := ollama.ChatRequest{
		Model:    p.ReportModel,
		Messages: messages,
		Stream:   false,
		Options: &ollama.Options{
			Temperature: 0.6,
			NumPredict:  numPredict,
			NumCtx:      numCtx,
		},
	}

	resp, err := p.ollamaChat(ctx, reqBody)
	if err != nil {
		return "", err
	}

	return postProcessReport(strings.TrimSpace(resp)), nil
}

// postProcessReport fixes common LLM output issues in the generated report.
func postProcessReport(content string) string {
	// Fix dollar signs that break markdown math rendering.
	// The LLM sometimes writes "$98.96 million" despite being told not to.
	// Replace "$" followed by a digit with "USD " to avoid math mode parsing.
	reDollar := regexp.MustCompile(`\$(\d)`)
	content = reDollar.ReplaceAllString(content, "USD $1")

	// Fix broken citation markers where LLM drops the opening "[".
	// e.g., "39%^cite:175]" → "39% [^cite:175]"
	reBrokenCite := regexp.MustCompile(`([^\[])(\^cite:\d+\])`)
	content = reBrokenCite.ReplaceAllString(content, "$1[${2}")

	// Strip non-Latin script leakage (qwen2.5 sometimes code-switches to Chinese).
	// Remove runs of CJK characters (U+4E00-U+9FFF, U+3000-U+303F).
	reCJK := regexp.MustCompile(`[\x{4E00}-\x{9FFF}\x{3000}-\x{303F}\x{FF00}-\x{FFEF}]+`)
	content = reCJK.ReplaceAllString(content, "")

	// Remove citation dump lines: lines that are ONLY citation markers with no prose.
	// e.g., "[^cite:6] [^cite:12] [^cite:65] ..."
	reCiteDump := regexp.MustCompile(`(?m)^\s*(\[\^cite:\d+\]\s*)+$`)
	content = reCiteDump.ReplaceAllString(content, "")

	// Remove formulaic "In summary, ..." / "In conclusion, ..." wrap-up paragraphs.
	// These add no new information and make the report feel AI-generated.
	// Match paragraph that starts with these phrases (after optional blank line)
	// and runs until the next blank line or heading.
	reSummaryPara := regexp.MustCompile(`(?m)\n\n(?:In summary|In conclusion|To summarize|Overall|To conclude),[\s\S]*?(?:\n\n|\n#|\z)`)
	content = reSummaryPara.ReplaceAllString(content, "\n\n")

	// Clean up multiple blank lines left by removals.
	reMultiBlank := regexp.MustCompile(`\n{3,}`)
	content = reMultiBlank.ReplaceAllString(content, "\n\n")

	return content
}

// =============================================================================
// MULTI-PASS REPORT GENERATION
//
// Generates reports section-by-section for dramatically higher quality:
//   1. Outline   — PlanningModel maps digests to 5-8 report sections (JSON)
//   2. Sections  — ProseModel generates each section with focused context
//   3. Summary   — ProseModel writes exec summary from actual sections
//   4. Takeaways — ProseModel writes key takeaways from actual sections
//   5. Assembly  — Concatenate all pieces into final report
// =============================================================================

// generateReportMultiPass generates a report section-by-section for higher quality.
// Falls back to single-shot generateReportWithCitations if outline fails.
func (p *Pipeline) generateReportMultiPass(
	ctx context.Context,
	title string,
	digests []Digest,
	sources []Source,
	startTime time.Time,
) (string, error) {
	// === Phase 4a: OUTLINE ===
	log.Printf("[research] multi-pass: generating outline from %d digests", len(digests))
	p.emit(ProgressEvent{
		Phase:  "report",
		Status: "Creating report outline...",
		Data: SectionProgressData{
			Phase:          "outline",
			ElapsedSeconds: int(time.Since(startTime).Seconds()),
		},
	})

	outline, err := p.generateOutline(ctx, title, digests)
	if err != nil {
		log.Printf("[research] outline failed, falling back to single-shot: %v", err)
		return p.generateReportWithCitations(ctx, title, digests, sources)
	}
	log.Printf("[research] outline: %d sections", len(outline.Sections))

	// Build digest lookup map.
	digestsByName := make(map[string]Digest, len(digests))
	for _, d := range digests {
		digestsByName[d.Name] = d
	}

	// === VRAM swap: PlanningModel → ProseModel ===
	p.unloadModel(p.PlanningModel)
	time.Sleep(3 * time.Second)

	// === Phase 4b: SECTION-BY-SECTION GENERATION ===
	totalSections := len(outline.Sections)
	sections := make([]GeneratedSection, totalSections)
	successCount := 0

	for i, outlineSection := range outline.Sections {
		if ctx.Err() != nil {
			break
		}

		relevantDigests, sourceIndex, _ := partitionSourcesForSection(outlineSection, digestsByName, sources)

		if len(relevantDigests) == 0 {
			log.Printf("[research] section %d %q has no matching digests, skipping", i, outlineSection.Title)
			sections[i] = GeneratedSection{
				Index: i,
				Title: outlineSection.Title,
				Error: fmt.Errorf("no matching digests"),
			}
			continue
		}

		gen, err := p.generateSection(ctx, outlineSection, relevantDigests, sourceIndex, i, totalSections, startTime)
		if err != nil {
			log.Printf("[research] section %d %q failed: %v", i, outlineSection.Title, err)
			sections[i] = *gen
			continue
		}

		sections[i] = *gen
		successCount++
		log.Printf("[research] section %d/%d %q: %d words, %d citations",
			i+1, totalSections, gen.Title, gen.WordCount, gen.SourceCount)
	}

	// If fewer than 3 sections succeeded, fall back to single-shot.
	if successCount < 3 {
		log.Printf("[research] only %d sections succeeded, falling back to single-shot", successCount)
		// Swap ProseModel → ReportModel for single-shot fallback.
		p.unloadModel(p.ProseModel)
		time.Sleep(3 * time.Second)
		return p.generateReportWithCitations(ctx, title, digests, sources)
	}

	// === Phase 4c: REFINEMENT PASS ===
	for i := range sections {
		if sections[i].Error != nil {
			continue
		}
		_, sourceIndex, _ := partitionSourcesForSection(outline.Sections[i], digestsByName, sources)
		p.refineSectionIfNeeded(ctx, &sections[i], sourceIndex)
	}

	// === Phase 4d: EXECUTIVE SUMMARY & KEY TAKEAWAYS ===
	p.emit(ProgressEvent{
		Phase:  "report",
		Status: "Writing executive summary...",
		Data: SectionProgressData{
			Phase:             "summary",
			SectionsCompleted: totalSections,
			SectionsTotal:     totalSections,
			ElapsedSeconds:    int(time.Since(startTime).Seconds()),
		},
	})

	execSummary, err := p.generateExecSummary(ctx, title, sections)
	if err != nil {
		log.Printf("[research] exec summary failed: %v", err)
		execSummary = ""
	}

	p.emit(ProgressEvent{
		Phase:  "report",
		Status: "Writing key takeaways...",
		Data: SectionProgressData{
			Phase:          "takeaways",
			ElapsedSeconds: int(time.Since(startTime).Seconds()),
		},
	})

	keyTakeaways, err := p.generateKeyTakeaways(ctx, title, sections)
	if err != nil {
		log.Printf("[research] key takeaways failed: %v", err)
		keyTakeaways = ""
	}

	// === Phase 4e: ASSEMBLY ===
	report := assembleReport(title, execSummary, sections, keyTakeaways)

	totalWords := len(strings.Fields(report))
	totalCitations := len(extractCitationIDs(report))
	log.Printf("[research] multi-pass complete: %d words, %d citations, %d/%d sections",
		totalWords, totalCitations, successCount, totalSections)

	return postProcessReport(report), nil
}

// generateOutline creates a structured report outline mapping digests to sections.
func (p *Pipeline) generateOutline(ctx context.Context, title string, digests []Digest) (*ReportOutline, error) {
	var digestInfo strings.Builder
	for _, d := range digests {
		preview := d.Summary
		if len(preview) > 300 {
			preview = preview[:300] + "..."
		}
		digestInfo.WriteString(fmt.Sprintf("- **%s** (%d sources): %s\n", d.Name, d.SourceCount, preview))
	}

	prompt := fmt.Sprintf(OutlinePrompt, title, digestInfo.String())

	messages := []ollama.Message{
		{Role: "user", Content: prompt},
	}

	reqBody := ollama.ChatRequest{
		Model:    p.PlanningModel,
		Messages: messages,
		Stream:   false,
		Format:   "json",
		Options: &ollama.Options{
			Temperature: 0.3,
			NumPredict:  researchNumPredict(p.PlanningModel, 1024),
			NumCtx:      researchNumCtx(p.PlanningModel),
		},
	}

	resp, err := p.ollamaChat(ctx, reqBody)
	if err != nil {
		return nil, fmt.Errorf("outline generation failed: %w", err)
	}

	var outline ReportOutline
	if err := json.Unmarshal([]byte(resp), &outline); err != nil {
		log.Printf("[research] outline JSON parse failed, trying fallback: %v", err)
		return fallbackOutline(digests), nil
	}

	if len(outline.Sections) == 0 {
		return fallbackOutline(digests), nil
	}

	return &outline, nil
}

// fallbackOutline creates a simple 1:1 mapping of digests to sections.
func fallbackOutline(digests []Digest) *ReportOutline {
	var sections []OutlineSection
	for _, d := range digests {
		sections = append(sections, OutlineSection{
			Title:       d.Name,
			Description: fmt.Sprintf("Analysis of %s based on %d sources", d.Name, d.SourceCount),
			DigestNames: []string{d.Name},
			Priority:    2,
		})
	}
	return &ReportOutline{Sections: sections}
}

// partitionSourcesForSection returns the digests and source index relevant to a section.
func partitionSourcesForSection(
	section OutlineSection,
	digestsByName map[string]Digest,
	allSources []Source,
) ([]Digest, string, []Source) {
	var relevant []Digest
	sourceIDs := make(map[int]bool)

	for _, name := range section.DigestNames {
		if d, ok := digestsByName[name]; ok {
			relevant = append(relevant, d)
			for _, s := range d.Sources {
				sourceIDs[s.ID] = true
			}
		}
	}

	// Build source index from relevant sources only (no artificial cap).
	var sourceText strings.Builder
	var sectionSources []Source
	for _, s := range allSources {
		if sourceIDs[s.ID] {
			sourceText.WriteString(fmt.Sprintf("[%d] %s (%s)\n", s.ID, s.Title, s.Domain))
			sectionSources = append(sectionSources, s)
		}
	}

	return relevant, sourceText.String(), sectionSources
}

// generateSection generates one section of the report from its mapped digests.
func (p *Pipeline) generateSection(
	ctx context.Context,
	section OutlineSection,
	relevantDigests []Digest,
	sourceIndex string,
	sectionIdx int,
	totalSections int,
	startTime time.Time,
) (*GeneratedSection, error) {
	// Build full digest text for this section (no truncation — each section
	// only gets 1-3 digests, well within 4K prompt budget).
	var digestText strings.Builder
	for _, d := range relevantDigests {
		digestText.WriteString(fmt.Sprintf("### %s\n%s\n\n", d.Name, d.Summary))
	}

	prompt := fmt.Sprintf(SectionPrompt, section.Title, section.Description, digestText.String(), sourceIndex)

	messages := []ollama.Message{
		{Role: "system", Content: "You are a professional research report writer. Write polished analytical prose. Every claim must cite sources using [^cite:N] format."},
		{Role: "user", Content: prompt},
	}

	promptLen := len(prompt)
	log.Printf("[research] section %d/%d %q: prompt %d chars (~%d tokens), model=%s",
		sectionIdx+1, totalSections, section.Title, promptLen, promptLen/4, p.ProseModel)

	// Emit progress.
	p.emit(ProgressEvent{
		Phase:  "report",
		Status: fmt.Sprintf("Writing section %d/%d: %s", sectionIdx+1, totalSections, section.Title),
		Data: SectionProgressData{
			Phase:             "section",
			SectionIndex:      sectionIdx,
			SectionTitle:      section.Title,
			SectionsCompleted: sectionIdx,
			SectionsTotal:     totalSections,
			ElapsedSeconds:    int(time.Since(startTime).Seconds()),
		},
	})

	reqBody := ollama.ChatRequest{
		Model:    p.ProseModel,
		Messages: messages,
		Stream:   false,
		Options: &ollama.Options{
			Temperature: 0.6,
			NumPredict:  researchNumPredict(p.ProseModel, 4096),
			NumCtx:      researchNumCtx(p.ProseModel),
		},
	}

	resp, err := p.ollamaChat(ctx, reqBody)
	if err != nil {
		return &GeneratedSection{
			Index: sectionIdx,
			Title: section.Title,
			Error: err,
		}, err
	}

	content := postProcessReport(strings.TrimSpace(resp))
	wordCount := len(strings.Fields(content))
	citationIDs := extractCitationIDs(content)

	return &GeneratedSection{
		Index:       sectionIdx,
		Title:       section.Title,
		Content:     content,
		CitationIDs: citationIDs,
		WordCount:   wordCount,
		SourceCount: len(citationIDs),
	}, nil
}

// extractCitationIDs parses all [^cite:N] markers from content.
func extractCitationIDs(content string) []int {
	re := regexp.MustCompile(`\[\^cite:(\d+)\]`)
	matches := re.FindAllStringSubmatch(content, -1)
	seen := make(map[int]bool)
	var ids []int
	for _, m := range matches {
		if len(m) >= 2 {
			var id int
			fmt.Sscanf(m[1], "%d", &id)
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	return ids
}

// refineSectionIfNeeded enhances citation density if a section has too few.
func (p *Pipeline) refineSectionIfNeeded(ctx context.Context, section *GeneratedSection, sourceIndex string) {
	const minCitations = 5
	if len(section.CitationIDs) >= minCitations || section.Error != nil {
		return
	}

	log.Printf("[research] section %q has %d citations (min %d), refining...",
		section.Title, len(section.CitationIDs), minCitations)

	prompt := fmt.Sprintf(`Improve the following research report section by adding more source citations.

Current section:
%s

Source Index (cite by ID using [^cite:N] format):
%s

Rules:
- Add [^cite:N] citations to every sentence with a factual claim
- Do NOT change the content or meaning — only add citations
- Target: 8-15 citations minimum
- Return the full improved section text

Improved section:`, section.Content, sourceIndex)

	messages := []ollama.Message{
		{Role: "user", Content: prompt},
	}

	reqBody := ollama.ChatRequest{
		Model:    p.ProseModel,
		Messages: messages,
		Stream:   false,
		Options: &ollama.Options{
			Temperature: 0.3,
			NumPredict:  researchNumPredict(p.ProseModel, 4096),
			NumCtx:      researchNumCtx(p.ProseModel),
		},
	}

	resp, err := p.ollamaChat(ctx, reqBody)
	if err != nil {
		log.Printf("[research] refinement failed for %q: %v", section.Title, err)
		return
	}

	refined := postProcessReport(strings.TrimSpace(resp))
	newCitations := extractCitationIDs(refined)
	if len(newCitations) > len(section.CitationIDs) {
		origCount := len(section.CitationIDs)
		section.Content = refined
		section.CitationIDs = newCitations
		section.WordCount = len(strings.Fields(refined))
		section.SourceCount = len(newCitations)
		log.Printf("[research] section %q refined: %d → %d citations", section.Title, origCount, len(newCitations))
	}
}

// generateExecSummary generates the executive summary from completed sections.
func (p *Pipeline) generateExecSummary(ctx context.Context, title string, sections []GeneratedSection) (string, error) {
	var sectionText strings.Builder
	for _, s := range sections {
		if s.Error != nil {
			continue
		}
		preview := s.Content
		if len(preview) > 600 {
			preview = preview[:600] + "..."
		}
		sectionText.WriteString(fmt.Sprintf("## %s\n%s\n\n", s.Title, preview))
	}

	prompt := fmt.Sprintf(ExecSummaryPrompt, title, sectionText.String())
	messages := []ollama.Message{
		{Role: "user", Content: prompt},
	}

	reqBody := ollama.ChatRequest{
		Model:    p.ProseModel,
		Messages: messages,
		Stream:   false,
		Options: &ollama.Options{
			Temperature: 0.5,
			NumPredict:  researchNumPredict(p.ProseModel, 1024),
			NumCtx:      researchNumCtx(p.ProseModel),
		},
	}

	resp, err := p.ollamaChat(ctx, reqBody)
	if err != nil {
		return "", err
	}
	return postProcessReport(strings.TrimSpace(resp)), nil
}

// generateKeyTakeaways generates key takeaways from completed sections.
func (p *Pipeline) generateKeyTakeaways(ctx context.Context, title string, sections []GeneratedSection) (string, error) {
	var sectionText strings.Builder
	for _, s := range sections {
		if s.Error != nil {
			continue
		}
		preview := s.Content
		if len(preview) > 500 {
			preview = preview[:500] + "..."
		}
		sectionText.WriteString(fmt.Sprintf("## %s\n%s\n\n", s.Title, preview))
	}

	prompt := fmt.Sprintf(KeyTakeawaysPrompt, title, sectionText.String())
	messages := []ollama.Message{
		{Role: "user", Content: prompt},
	}

	reqBody := ollama.ChatRequest{
		Model:    p.ProseModel,
		Messages: messages,
		Stream:   false,
		Options: &ollama.Options{
			Temperature: 0.5,
			NumPredict:  researchNumPredict(p.ProseModel, 1024),
			NumCtx:      researchNumCtx(p.ProseModel),
		},
	}

	resp, err := p.ollamaChat(ctx, reqBody)
	if err != nil {
		return "", err
	}
	return postProcessReport(strings.TrimSpace(resp)), nil
}

// assembleReport concatenates all generated pieces into the final markdown report.
func assembleReport(title string, execSummary string, sections []GeneratedSection, keyTakeaways string) string {
	var b strings.Builder

	b.WriteString(fmt.Sprintf("# %s\n\n", title))

	if execSummary != "" {
		b.WriteString("## Executive Summary\n\n")
		b.WriteString(execSummary)
		b.WriteString("\n\n")
	}

	for _, s := range sections {
		if s.Error != nil {
			continue
		}
		b.WriteString(fmt.Sprintf("## %s\n\n", s.Title))
		b.WriteString(s.Content)
		b.WriteString("\n\n")
	}

	if keyTakeaways != "" {
		b.WriteString("## Key Takeaways\n\n")
		b.WriteString(keyTakeaways)
		b.WriteString("\n")
	}

	return b.String()
}

// parallelDigestWithIDs runs digests in parallel with URL dedup and citation ID assignment.
func (p *Pipeline) parallelDigestWithIDs(
	ctx context.Context,
	plan *ResearchPlan,
	subTopicResults map[int][]SearchBatch,
	agentSources []AgentSourceInfo,
	seenURLs map[string]int,
	sourceIDCounter *int,
	startTime time.Time,
) []Digest {
	var (
		digests  []Digest
		mu       sync.Mutex
		wg       sync.WaitGroup
		sem      = make(chan struct{}, 3)
		complete int32
	)

	for i, st := range plan.SubTopics {
		wg.Add(1)
		idx := i
		subTopic := st

		go func() {
			defer wg.Done()

			// Check context before acquiring semaphore — if the research
			// was cancelled (client disconnect / timeout), skip work.
			select {
			case <-ctx.Done():
				return
			case sem <- struct{}{}:
			}
			defer func() { <-sem }()

			mu.Lock()
			agentSources[idx].Status = "digesting"
			elapsed := int(time.Since(startTime).Seconds())
			p.emit(ProgressEvent{
				Phase:  "digest",
				Status: fmt.Sprintf("Summarizing: %s", subTopic.Name),
				Data: DigestProgressData{
					Phase:            "digest",
					DigestsCompleted: int(complete),
					DigestsTotal:     len(plan.SubTopics),
					AgentSources:     copyAgentSources(agentSources),
					ElapsedSeconds:   elapsed,
				},
			})
			mu.Unlock()

			batches := subTopicResults[idx]
			log.Printf("[research] digest starting for %q (%d batches)", subTopic.Name, len(batches))
			summary, sources := p.digestSubTopicWithIDs(ctx, subTopic.Name, batches, seenURLs, sourceIDCounter, &mu)
			log.Printf("[research] digest complete for %q (%d sources, %d chars)", subTopic.Name, len(sources), len(summary))

			mu.Lock()
			agentSources[idx].Status = "complete"
			complete++
			digests = append(digests, Digest{
				SubTopicIndex: idx,
				Name:          subTopic.Name,
				Summary:       summary,
				SourceCount:   agentSources[idx].SourceCount,
				Sources:       sources,
			})
			mu.Unlock()
		}()
	}

	wg.Wait()

	sort.Slice(digests, func(i, j int) bool {
		return digests[i].SubTopicIndex < digests[j].SubTopicIndex
	})

	elapsed := int(time.Since(startTime).Seconds())
	p.emit(ProgressEvent{
		Phase:  "digest",
		Status: "All sub-topics summarized",
		Data: DigestProgressData{
			Phase:            "digest",
			DigestsCompleted: len(digests),
			DigestsTotal:     len(plan.SubTopics),
			AgentSources:     copyAgentSources(agentSources),
			ElapsedSeconds:   elapsed,
		},
	})

	return digests
}

// digestSubTopicWithIDs is the dedup-aware version of digestSubTopic.
// Uses enhanced token budget (1536) for richer, more detailed digests.
func (p *Pipeline) digestSubTopicWithIDs(
	ctx context.Context,
	topicName string,
	batches []SearchBatch,
	seenURLs map[string]int,
	sourceIDCounter *int,
	mu *sync.Mutex,
) (string, []Source) {
	var resultText strings.Builder
	var sources []Source

	for _, batch := range batches {
		for _, r := range batch.Results {
			// Assign citation ID (deduplicated).
			mu.Lock()
			id, exists := seenURLs[r.URL]
			if !exists {
				id = *sourceIDCounter
				seenURLs[r.URL] = id
				*sourceIDCounter++
			}
			mu.Unlock()

			resultText.WriteString(fmt.Sprintf("- [%d] %s (%s)\n  %s\n", id, r.Title, r.Domain, truncate(r.Snippet, 800)))
			sources = append(sources, Source{
				ID:     id,
				Title:  r.Title,
				URL:    r.URL,
				Domain: r.Domain,
			})
		}
	}

	if resultText.Len() == 0 {
		return "No search results found for this sub-topic.", sources
	}

	prompt := fmt.Sprintf(DigestPrompt, topicName, resultText.String())

	messages := []ollama.Message{
		{Role: "user", Content: prompt},
	}

	reqBody := ollama.ChatRequest{
		Model:    p.DigestModel,
		Messages: messages,
		Stream:   false,
		Options: &ollama.Options{
			Temperature: 0.3,
			NumPredict:  researchNumPredict(p.DigestModel, 1536),
			NumCtx:      researchNumCtx(p.DigestModel),
		},
	}

	resp, err := p.ollamaChat(ctx, reqBody)
	if err != nil {
		log.Printf("[research] digest failed for %q: %v", topicName, err)
		return "Summary generation failed.", sources
	}

	return strings.TrimSpace(resp), sources
}

// =============================================================================
// PHASE 1: PLAN GENERATION
// =============================================================================

func (p *Pipeline) generatePlan(ctx context.Context, userQuery string) (*ResearchPlan, error) {
	prompt := fmt.Sprintf(PlanPrompt, userQuery)

	messages := []ollama.Message{
		{Role: "user", Content: prompt},
	}

	// Use JSON format mode for structured output.
	reqBody := ollama.ChatRequest{
		Model:    p.PlanningModel,
		Messages: messages,
		Stream:   false,
		Format:   "json",
		Options: &ollama.Options{
			Temperature: 0.3,
			NumPredict:  researchNumPredict(p.PlanningModel, 768),
			NumCtx:      researchNumCtx(p.PlanningModel),
		},
	}

	resp, err := p.ollamaChat(ctx, reqBody)
	if err != nil {
		return nil, fmt.Errorf("ollama chat failed: %w", err)
	}

	// Parse JSON response.
	var plan ResearchPlan
	if err := json.Unmarshal([]byte(resp), &plan); err != nil {
		return nil, fmt.Errorf("failed to parse plan JSON: %w (response: %s)", err, truncate(resp, 200))
	}

	// Validate plan has content.
	if plan.Title == "" || len(plan.SubTopics) == 0 {
		return nil, fmt.Errorf("empty research plan from LLM")
	}

	return &plan, nil
}

// =============================================================================
// PHASE 3: DIGEST
// =============================================================================

func (p *Pipeline) digestSubTopic(ctx context.Context, topicName string, batches []SearchBatch) (string, []Source) {
	// Format search results for the LLM.
	var resultText strings.Builder
	var sources []Source

	for _, batch := range batches {
		for _, r := range batch.Results {
			resultText.WriteString(fmt.Sprintf("- %s (%s)\n  %s\n", r.Title, r.Domain, truncate(r.Snippet, 500)))
			sources = append(sources, Source{
				Title:  r.Title,
				URL:    r.URL,
				Domain: r.Domain,
			})
		}
	}

	if resultText.Len() == 0 {
		return "No search results found for this sub-topic.", sources
	}

	prompt := fmt.Sprintf(DigestPrompt, topicName, resultText.String())

	messages := []ollama.Message{
		{Role: "user", Content: prompt},
	}

	reqBody := ollama.ChatRequest{
		Model:    p.DigestModel,
		Messages: messages,
		Stream:   false,
		Options: &ollama.Options{
			Temperature: 0.3,
			NumPredict:  researchNumPredict(p.DigestModel, 1536),
			NumCtx:      researchNumCtx(p.DigestModel),
		},
	}

	resp, err := p.ollamaChat(ctx, reqBody)
	if err != nil {
		log.Printf("[research] digest failed for %q: %v", topicName, err)
		return "Summary generation failed.", sources
	}

	return strings.TrimSpace(resp), sources
}

// =============================================================================
// PHASE 4: REPORT GENERATION
// =============================================================================

func (p *Pipeline) generateReport(ctx context.Context, title string, digests []Digest) (string, error) {
	// Build digest summaries for the prompt.
	var digestText strings.Builder
	for _, d := range digests {
		digestText.WriteString(fmt.Sprintf("### %s (%d sources)\n%s\n\n", d.Name, d.SourceCount, d.Summary))
	}

	prompt := fmt.Sprintf(ReportPrompt, title, digestText.String())

	messages := []ollama.Message{
		{Role: "user", Content: prompt},
	}

	reqBody := ollama.ChatRequest{
		Model:    p.ReportModel,
		Messages: messages,
		Stream:   false,
		Options: &ollama.Options{
			Temperature: 0.4,
			NumPredict:  researchNumPredict(p.ReportModel, 4096),
			NumCtx:      researchNumCtx(p.ReportModel),
		},
	}

	resp, err := p.ollamaChat(ctx, reqBody)
	if err != nil {
		return "", fmt.Errorf("report generation failed: %w", err)
	}

	return strings.TrimSpace(resp), nil
}

// fallbackReport concatenates digests when LLM report generation fails.
// Converts bracket [N] citations to [^cite:N] format for the frontend citation plugin.
func (p *Pipeline) fallbackReport(title string, digests []Digest) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("## %s\n\n", title))

	// Write executive summary from first digest if available.
	if len(digests) > 0 {
		b.WriteString("### Executive Summary\n\n")
		// Take first 2-3 sentences from each digest for summary.
		for _, d := range digests {
			sentences := strings.SplitN(d.Summary, ". ", 3)
			if len(sentences) > 0 {
				summary := sentences[0]
				if len(sentences) > 1 {
					summary += ". " + sentences[1]
				}
				b.WriteString(convertBracketCitations(summary) + ". ")
			}
		}
		b.WriteString("\n\n")
	}

	for _, d := range digests {
		b.WriteString(fmt.Sprintf("### %s\n\n%s\n\n", d.Name, convertBracketCitations(d.Summary)))
	}

	b.WriteString("### Sources\n\n")
	seen := make(map[string]bool)
	for _, d := range digests {
		for _, s := range d.Sources {
			if !seen[s.URL] {
				seen[s.URL] = true
				b.WriteString(fmt.Sprintf("- [%s](%s)\n", s.Title, s.URL))
			}
		}
	}
	return b.String()
}

// convertBracketCitations converts [N] style citations to [^cite:N] format
// for the frontend's remark-rigrun-citations plugin.
func convertBracketCitations(text string) string {
	// Match [N] where N is 1-3 digits, but not markdown links [text](url).
	result := strings.Builder{}
	i := 0
	for i < len(text) {
		if text[i] == '[' && i+1 < len(text) {
			// Check if this is a simple [N] citation (not a markdown link).
			j := i + 1
			for j < len(text) && text[j] >= '0' && text[j] <= '9' {
				j++
			}
			if j > i+1 && j < len(text) && text[j] == ']' {
				// Check it's not followed by ( which would make it a markdown link.
				if j+1 >= len(text) || text[j+1] != '(' {
					num := text[i+1 : j]
					result.WriteString("[^cite:" + num + "]")
					i = j + 1
					continue
				}
			}
		}
		result.WriteByte(text[i])
		i++
	}
	return result.String()
}

// =============================================================================
// PARALLEL DIGEST
// =============================================================================

// parallelDigest runs all sub-topic digests concurrently (max 3 at a time).
func (p *Pipeline) parallelDigest(
	ctx context.Context,
	plan *ResearchPlan,
	subTopicResults map[int][]SearchBatch,
	agentSources []AgentSourceInfo,
	startTime time.Time,
) []Digest {
	var (
		digests  []Digest
		mu       sync.Mutex
		wg       sync.WaitGroup
		sem      = make(chan struct{}, 3) // max 3 concurrent digests
		complete int32
	)

	for i, st := range plan.SubTopics {
		wg.Add(1)
		idx := i
		subTopic := st

		go func() {
			defer wg.Done()

			// Check context before acquiring semaphore — if the research
			// was cancelled (client disconnect / timeout), skip work.
			select {
			case <-ctx.Done():
				return
			case sem <- struct{}{}:
			}
			defer func() { <-sem }()

			mu.Lock()
			agentSources[idx].Status = "digesting"
			elapsed := int(time.Since(startTime).Seconds())
			p.emit(ProgressEvent{
				Phase:  "digest",
				Status: fmt.Sprintf("Summarizing: %s", subTopic.Name),
				Data: DigestProgressData{
					Phase:            "digest",
					DigestsCompleted: int(complete),
					DigestsTotal:     len(plan.SubTopics),
					AgentSources:     copyAgentSources(agentSources),
					ElapsedSeconds:   elapsed,
				},
			})
			mu.Unlock()

			batches := subTopicResults[idx]
			summary, sources := p.digestSubTopic(ctx, subTopic.Name, batches)

			mu.Lock()
			agentSources[idx].Status = "complete"
			complete++
			digests = append(digests, Digest{
				SubTopicIndex: idx,
				Name:          subTopic.Name,
				Summary:       summary,
				SourceCount:   agentSources[idx].SourceCount,
				Sources:       sources,
			})
			mu.Unlock()
		}()
	}

	wg.Wait()

	// Sort by SubTopicIndex to maintain deterministic order.
	sort.Slice(digests, func(i, j int) bool {
		return digests[i].SubTopicIndex < digests[j].SubTopicIndex
	})

	// Emit final digest progress.
	elapsed := int(time.Since(startTime).Seconds())
	p.emit(ProgressEvent{
		Phase:  "digest",
		Status: "All sub-topics summarized",
		Data: DigestProgressData{
			Phase:            "digest",
			DigestsCompleted: len(digests),
			DigestsTotal:     len(plan.SubTopics),
			AgentSources:     copyAgentSources(agentSources),
			ElapsedSeconds:   elapsed,
		},
	})

	return digests
}

// =============================================================================
// OLLAMA HTTP CLIENT (direct request to support Format field)
// =============================================================================

func (p *Pipeline) ollamaChat(ctx context.Context, req ollama.ChatRequest) (string, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return "", fmt.Errorf("marshal request: %w", err)
	}

	url := p.OllamaURL + "/api/chat"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("create request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 900 * time.Second}
	resp, err := client.Do(httpReq)
	if err != nil {
		return "", fmt.Errorf("ollama request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1024))
		if err != nil {
			return "", fmt.Errorf("ollama returned %d (failed to read body: %v)", resp.StatusCode, err)
		}
		return "", fmt.Errorf("ollama returned %d: %s", resp.StatusCode, string(respBody))
	}

	var chatResp ollama.ChatResponse
	if err := json.NewDecoder(resp.Body).Decode(&chatResp); err != nil {
		return "", fmt.Errorf("decode response: %w", err)
	}

	return chatResp.Message.Content, nil
}

// unloadModel tells Ollama to immediately unload a model from VRAM.
// This frees GPU memory before loading a larger context for report generation.
func (p *Pipeline) unloadModel(model string) {
	reqBody := map[string]interface{}{
		"model":      model,
		"keep_alive": 0,
	}
	body, err := json.Marshal(reqBody)
	if err != nil {
		log.Printf("[research] failed to marshal unload request: %v", err)
		return
	}

	url := p.OllamaURL + "/api/generate"
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		log.Printf("[research] failed to create unload request: %v", err)
		return
	}
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		log.Printf("[research] failed to unload model %s: %v", model, err)
		return
	}
	resp.Body.Close()
	log.Printf("[research] unloaded model %s from VRAM", model)
}

// =============================================================================
// HELPERS
// =============================================================================

func (p *Pipeline) emitPlanEvent(plan *ResearchPlan, totalQ int) {
	subTopicInfos := make([]SubTopicInfo, len(plan.SubTopics))
	for i, st := range plan.SubTopics {
		subTopicInfos[i] = SubTopicInfo{
			Name:       st.Name,
			Queries:    st.Queries,
			AgentIndex: i,
		}
	}
	p.emit(ProgressEvent{
		Phase:  "plan",
		Status: fmt.Sprintf("Research plan: %d sub-topics, %d queries", len(plan.SubTopics), totalQ),
		Data: PlanData{
			Title:        plan.Title,
			SubTopics:    subTopicInfos,
			TotalQueries: totalQ,
		},
	})
}

func (p *Pipeline) runSearch(ctx context.Context, plan *ResearchPlan, startTime time.Time) ([]AgentSourceInfo, *SearchAllResult, error) {
	agentSources := make([]AgentSourceInfo, len(plan.SubTopics))
	for i, st := range plan.SubTopics {
		agentSources[i] = AgentSourceInfo{
			AgentIndex: i,
			Name:       st.Name,
			Status:     "searching",
		}
	}

	totalQ := plan.TotalQueries()
	queriesCompleted := 0
	totalSources := 0

	searchResult, err := SearchAll(ctx, plan, p.Search, func(query string, subTopicIdx int, resultCount int) {
		queriesCompleted++
		totalSources += resultCount
		agentSources[subTopicIdx].SourceCount += resultCount

		elapsed := int(time.Since(startTime).Seconds())
		p.emit(ProgressEvent{
			Phase:  "search",
			Status: fmt.Sprintf("Searching... %d/%d queries, %d sources", queriesCompleted, totalQ, totalSources),
			Data: SearchProgressData{
				Phase:            "search",
				QueriesCompleted: queriesCompleted,
				QueriesTotal:     totalQ,
				SourcesFound:     totalSources,
				CurrentQuery:     query,
				AgentSources:     copyAgentSources(agentSources),
				ElapsedSeconds:   elapsed,
			},
		})
	})
	if err != nil {
		return nil, nil, fmt.Errorf("search phase failed: %w", err)
	}

	return agentSources, searchResult, nil
}

func groupBySubTopic(result *SearchAllResult) map[int][]SearchBatch {
	m := make(map[int][]SearchBatch)
	for _, batch := range result.Batches {
		// Sort results by credibility score before digest (T12-3).
		SortResultsByCredibility(batch.Results)
		m[batch.SubTopicIndex] = append(m[batch.SubTopicIndex], batch)
	}
	return m
}

func (p *Pipeline) finishReport(title, content string, sources []Source, digests []Digest, totalQueries int, startTime time.Time) *Report {
	totalTime := time.Since(startTime)

	digestInfos := make([]DigestInfo, len(digests))
	for i, d := range digests {
		digestInfos[i] = DigestInfo{
			AgentIndex:  d.SubTopicIndex,
			Name:        d.Name,
			Summary:     d.Summary,
			SourceCount: d.SourceCount,
		}
	}

	p.emit(ProgressEvent{
		Phase:  "complete",
		Status: fmt.Sprintf("Research complete: %d sources, %s", len(sources), formatDuration(totalTime)),
		Data: CompleteData{
			Title:          title,
			TotalSources:   len(sources),
			TotalQueries:   totalQueries,
			ElapsedSeconds: int(totalTime.Seconds()),
			Digests:        digestInfos,
			Sources:        sources,
		},
	})

	return &Report{
		Title:       title,
		Content:     content,
		Sources:     sources,
		TotalTime:   totalTime,
		QueryCount:  totalQueries,
		SourceCount: len(sources),
		Digests:     digests,
	}
}

func findSource(sources []Source, url string) (*Source, bool) {
	for i := range sources {
		if sources[i].URL == url {
			return &sources[i], true
		}
	}
	return nil, false
}

func trimPlanToLimit(plan *ResearchPlan, limit int) {
	total := 0
	for i := range plan.SubTopics {
		remaining := limit - total
		if remaining <= 0 {
			plan.SubTopics = plan.SubTopics[:i]
			return
		}
		if len(plan.SubTopics[i].Queries) > remaining {
			plan.SubTopics[i].Queries = plan.SubTopics[i].Queries[:remaining]
		}
		total += len(plan.SubTopics[i].Queries)
	}
}

func (p *Pipeline) emit(event ProgressEvent) {
	if p.Progress != nil {
		if event.Phase == "complete" {
			// Complete event is critical — block until delivered.
			p.Progress <- event
			return
		}
		select {
		case p.Progress <- event:
		default:
			log.Printf("[research] emit: dropping event phase=%s (channel full)", event.Phase)
		}
	}
}

func (p *Pipeline) trimPlan(plan *ResearchPlan) {
	total := 0
	for i := range plan.SubTopics {
		remaining := p.Search.MaxQueries - total
		if remaining <= 0 {
			plan.SubTopics = plan.SubTopics[:i]
			return
		}
		if len(plan.SubTopics[i].Queries) > remaining {
			plan.SubTopics[i].Queries = plan.SubTopics[i].Queries[:remaining]
		}
		total += len(plan.SubTopics[i].Queries)
	}
}

func copyAgentSources(src []AgentSourceInfo) []AgentSourceInfo {
	dst := make([]AgentSourceInfo, len(src))
	copy(dst, src)
	return dst
}

func collectSources(digests []Digest) []Source {
	seen := make(map[string]bool)
	var sources []Source
	for _, d := range digests {
		for _, s := range d.Sources {
			if !seen[s.URL] {
				seen[s.URL] = true
				sources = append(sources, s)
			}
		}
	}
	return sources
}

func truncate(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}

func formatDuration(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	mins := int(d.Minutes())
	secs := int(d.Seconds()) % 60
	return fmt.Sprintf("%dm %ds", mins, secs)
}
