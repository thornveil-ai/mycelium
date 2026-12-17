// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package routingapi provides the extracted Routing HTTP service, including
// routing decisions, analytics, health/circuit-breaker overrides, per-user
// config, and the route-explain dry-run endpoint.
//
// Handlers were originally on the monolithic *Server struct in
// routing_handlers.go.
package routingapi

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jeranaias/mycelium/internal/httputil"
	"github.com/jeranaias/mycelium/internal/router"
	"github.com/jeranaias/mycelium/internal/security"
)

// maxRequestBodySize is the IL5 security limit for request bodies (1 MiB).
const maxRequestBodySize = 1 << 20

// =============================================================================
// STATS PROVIDER INTERFACE
// =============================================================================

// RoutingStats holds the subset of server stats needed by routing analytics.
type RoutingStats struct {
	TotalRequests  int64
	CacheHits      int64
	LocalRequests  int64
	CloudRequests  int64
	TotalCostCents float64
}

// StatsProvider abstracts access to server-level stats so that routingapi does
// not import the server package (avoiding import cycles).
type StatsProvider interface {
	GetRoutingStats() RoutingStats
}

// StatsProviderFunc adapts a plain function to the StatsProvider interface.
type StatsProviderFunc func() RoutingStats

// GetRoutingStats implements StatsProvider.
func (f StatsProviderFunc) GetRoutingStats() RoutingStats { return f() }

// =============================================================================
// SERVICE
// =============================================================================

// Service provides Routing HTTP handlers for routing decisions, analytics,
// health overrides, per-user config, and route explanation.
type Service struct {
	stats        StatsProvider
	paranoidGet  func() bool
	paranoidSet  func(bool)
	routingState *routingState
}

// NewService creates a new Routing service.
//
// Parameters:
//   - stats: provides routing analytics data (may not be nil).
//   - paranoidGet: returns the current paranoid-mode flag.
//   - paranoidSet: sets the paranoid-mode flag.
func NewService(stats StatsProvider, paranoidGet func() bool, paranoidSet func(bool)) *Service {
	return &Service{
		stats:       stats,
		paranoidGet: paranoidGet,
		paranoidSet: paranoidSet,
		routingState: &routingState{
			userConfigs:     make(map[string]*userRoutingConfig),
			healthOverrides: make(map[string]string),
		},
	}
}

// RegisterRoutes registers all Routing routes on the given mux.
func (svc *Service) RegisterRoutes(mux *http.ServeMux) {
	// /v1/ prefix routes
	mux.HandleFunc("POST /v1/routing/decide", svc.handleRoutingDecide)
	mux.HandleFunc("GET /v1/routing/analytics", svc.handleRoutingAnalytics)
	mux.HandleFunc("GET /v1/routing/config", svc.handleRoutingConfig)
	mux.HandleFunc("GET /v1/routing/health", svc.handleRoutingHealth)

	// /api/v1/ prefix routes
	mux.HandleFunc("POST /api/v1/routing/decide", svc.handleRoutingDecide)
	mux.HandleFunc("GET /api/v1/routing/analytics", svc.handleRoutingAnalytics)
	mux.HandleFunc("GET /api/v1/routing/health", svc.handleRoutingHealth)
	mux.HandleFunc("PUT /api/v1/routing/health/override", svc.handleRoutingHealthOverride)
	mux.HandleFunc("GET /api/v1/routing/config", svc.handleRoutingConfig)
	mux.HandleFunc("PUT /api/v1/routing/config", svc.handleRoutingConfigUpdate)

	// Route explain (dry-run)
	mux.HandleFunc("GET /v1/route/explain", svc.handleRouteExplain)
	mux.HandleFunc("GET /api/v1/route/explain", svc.handleRouteExplain)

	// Routing explain POST (W10: Routing Explainability)
	mux.HandleFunc("POST /v1/routing/explain", svc.handleRoutingExplain)
	mux.HandleFunc("POST /api/v1/routing/explain", svc.handleRoutingExplain)
}

// =============================================================================
// CLASSIFICATION LEVEL ENUM (AC-4: Information Flow Enforcement)
// =============================================================================

// ClassificationLevel represents a validated data classification for routing decisions.
// AC-4: Only canonical levels are accepted; invalid values are rejected at the API boundary.
type ClassificationLevel string

const (
	ClassUnclassified ClassificationLevel = "UNCLASSIFIED"
	ClassCUI          ClassificationLevel = "CUI"
	ClassFOUO         ClassificationLevel = "FOUO"
	ClassSecret       ClassificationLevel = "SECRET"
	ClassTopSecret    ClassificationLevel = "TOP_SECRET"
)

// ValidClassificationLevels is the canonical set of allowed classification values.
var ValidClassificationLevels = map[ClassificationLevel]bool{
	ClassUnclassified: true,
	ClassCUI:          true,
	ClassFOUO:         true,
	ClassSecret:       true,
	ClassTopSecret:    true,
}

// IsValidClassification returns true if the given string is a recognized classification level.
func IsValidClassification(s string) bool {
	return ValidClassificationLevels[ClassificationLevel(strings.ToUpper(strings.TrimSpace(s)))]
}

// =============================================================================
// REQUEST / RESPONSE TYPES
// =============================================================================

// RoutingDecideRequest is the request body for POST /api/v1/routing/decide.
type RoutingDecideRequest struct {
	Query          string              `json:"query"`
	Classification ClassificationLevel `json:"classification,omitempty"`
	SliderPosition float64             `json:"slider_position,omitempty"`
	Attachments    []string            `json:"attachments,omitempty"`
}

// RoutingExplanation provides details about why a routing decision was made.
type RoutingExplanation struct {
	Complexity string `json:"complexity"`
	QueryType  string `json:"query_type"`
	Reason     string `json:"reason"`
}

// RoutingDecideResponse is the response body for POST /api/v1/routing/decide.
type RoutingDecideResponse struct {
	Tier               string             `json:"tier"`
	ModelName          string             `json:"model_name"`
	Explanation        RoutingExplanation `json:"explanation"`
	EstimatedCostCents float64            `json:"estimated_cost_cents"`
	IsAutoRouted       bool               `json:"is_auto_routed"`
}

// RoutingAnalyticsResponse is the response body for GET /api/v1/routing/analytics.
type RoutingAnalyticsResponse struct {
	Period           string             `json:"period"`
	TotalDecisions   int64              `json:"total_decisions"`
	TierDistribution map[string]int64   `json:"tier_distribution"`
	TotalCostCents   float64            `json:"total_cost_cents"`
	AvgLatencyMs     map[string]float64 `json:"avg_latency_ms"`
}

// ProviderHealth represents the health status of a single routing provider.
type ProviderHealth struct {
	Tier             string    `json:"tier"`
	State            string    `json:"state"`
	LastCheck        time.Time `json:"last_check"`
	AvgLatencyMs     float64   `json:"avg_latency_ms"`
	LatencyEstimated bool      `json:"latency_estimated"`
}

// RoutingHealthResponse is the response body for GET /api/v1/routing/health.
type RoutingHealthResponse struct {
	Providers []ProviderHealth `json:"providers"`
}

// RoutingHealthOverrideRequest is the request body for PUT /api/v1/routing/health/override.
type RoutingHealthOverrideRequest struct {
	Tier  string `json:"tier"`
	State string `json:"state"`
}

// RoutingHealthOverrideResponse is the response body for PUT /api/v1/routing/health/override.
type RoutingHealthOverrideResponse struct {
	Success bool `json:"success"`
}

// RoutingConfigResponse is the response body for GET/PUT /api/v1/routing/config.
type RoutingConfigResponse struct {
	SliderPosition   float64  `json:"slider_position"`
	EnabledTiers     []string `json:"enabled_tiers"`
	DailyBudgetCents float64  `json:"daily_budget_cents"`
	ParanoidMode     bool     `json:"paranoid_mode"`
}

// RoutingConfigUpdateRequest is the request body for PUT /api/v1/routing/config.
type RoutingConfigUpdateRequest struct {
	SliderPosition   *float64 `json:"slider_position,omitempty"`
	EnabledTiers     []string `json:"enabled_tiers,omitempty"`
	DailyBudgetCents *float64 `json:"daily_budget_cents,omitempty"`
	ParanoidMode     *bool    `json:"paranoid_mode,omitempty"`
}

// RoutingConfigUpdateResponse is the response body for PUT /api/v1/routing/config.
type RoutingConfigUpdateResponse struct {
	Success bool                  `json:"success"`
	Config  RoutingConfigResponse `json:"config"`
}

// RouteExplainResponse is the response body for GET /v1/route/explain.
type RouteExplainResponse struct {
	ChosenTier      string  `json:"chosen_tier"`
	Reasoning       string  `json:"reasoning"`
	Classification  string  `json:"classification"`
	ComplexityScore string  `json:"complexity_score"`
	LatencyBudget   int     `json:"latency_budget"`
	QueryType       string  `json:"query_type"`
	EstimatedCost   float64 `json:"estimated_cost_cents"`
}

// =============================================================================
// ROUTING EXPLAIN (POST — W10: Routing Explainability)
// =============================================================================

// RoutingExplainRequest is the request body for POST /api/v1/routing/explain.
type RoutingExplainRequest struct {
	Prompt          string `json:"prompt"`
	ModelPreference string `json:"model_preference,omitempty"`
}

// RoutingExplainAlternative describes an alternative model that could serve the request.
type RoutingExplainAlternative struct {
	Model  string `json:"model"`
	Reason string `json:"reason"`
}

// RoutingExplainFactors describes the factors that influenced the routing decision.
type RoutingExplainFactors struct {
	PromptLength    int      `json:"prompt_length"`
	TaskType        string   `json:"task_type"`
	Complexity      string   `json:"complexity"`
	AvailableModels []string `json:"available_models"`
}

// RoutingExplainResponse is the response body for POST /api/v1/routing/explain.
type RoutingExplainResponse struct {
	SelectedModel string                      `json:"selected_model"`
	Reason        string                      `json:"reason"`
	Alternatives  []RoutingExplainAlternative `json:"alternatives"`
	Factors       RoutingExplainFactors       `json:"factors"`
}

// =============================================================================
// IN-MEMORY ROUTING STATE (per-user config + health overrides)
// =============================================================================

// userRoutingConfig holds per-user routing preferences.
type userRoutingConfig struct {
	SliderPosition   float64  `json:"slider_position"`
	EnabledTiers     []string `json:"enabled_tiers"`
	DailyBudgetCents float64  `json:"daily_budget_cents"`
}

// routingState holds in-memory routing configuration and health overrides.
// This is a simple in-memory store; a persistent backend would replace this.
type routingState struct {
	mu              sync.RWMutex
	userConfigs     map[string]*userRoutingConfig // keyed by userID
	healthOverrides map[string]string             // tier -> state override
}

func (rs *routingState) getUserConfig(userID string) userRoutingConfig {
	rs.mu.RLock()
	defer rs.mu.RUnlock()
	if cfg, ok := rs.userConfigs[userID]; ok {
		return *cfg
	}
	// Defaults
	return userRoutingConfig{
		SliderPosition:   0.5,
		EnabledTiers:     []string{"Local", "Haiku", "Sonnet"},
		DailyBudgetCents: 100.0,
	}
}

func (rs *routingState) setUserConfig(userID string, cfg userRoutingConfig) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	rs.userConfigs[userID] = &cfg
}

func (rs *routingState) getHealthOverride(tier string) (string, bool) {
	rs.mu.RLock()
	defer rs.mu.RUnlock()
	state, ok := rs.healthOverrides[tier]
	return state, ok
}

func (rs *routingState) setHealthOverride(tier, state string) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	rs.healthOverrides[tier] = state
}

// =============================================================================
// VALIDATION TABLES
// =============================================================================

// validTierNames are the recognized tier names for validation.
var validTierNames = map[string]bool{
	"Cache":  true,
	"Local":  true,
	"Auto":   true,
	"Cloud":  true,
	"Haiku":  true,
	"Sonnet": true,
	"Opus":   true,
	"GPT-4o": true,
}

// validHealthStates are the recognized circuit-breaker states.
var validHealthStates = map[string]bool{
	"closed":    true,
	"open":      true,
	"half-open": true,
}

// tierModelName returns a model name string for a given tier.
func tierModelName(tier string) string {
	switch tier {
	case "Cache":
		return "cache"
	case "Local":
		return "ollama-local"
	case "Auto", "Cloud":
		return "openrouter-auto"
	case "Haiku":
		return "claude-3-5-haiku"
	case "Sonnet":
		return "claude-3-5-sonnet"
	case "Opus":
		return "claude-opus-4-5"
	case "GPT-4o":
		return "gpt-4o"
	default:
		return "unknown"
	}
}

// =============================================================================
// HANDLERS
// =============================================================================

// handleRoutingDecide handles POST /api/v1/routing/decide.
// Routes a query to the appropriate model tier based on complexity, classification,
// and the user's slider position.
func (svc *Service) handleRoutingDecide(w http.ResponseWriter, r *http.Request) {
	userID := httputil.GetUserID(r)

	// Limit request body size to prevent DoS.
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodySize)

	var req RoutingDecideRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidBody(err))
		return
	}

	if req.Query == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("query", "query is required and must not be empty"))
		return
	}

	// AC-4: Validate classification level at the API boundary.
	// Invalid values are rejected before any routing decision is made.
	if req.Classification != "" && !IsValidClassification(string(req.Classification)) {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("classification",
			fmt.Sprintf("invalid classification level %q; valid levels: UNCLASSIFIED, CUI, FOUO, SECRET, TOP_SECRET",
				req.Classification)))
		return
	}

	// Parse classification (default: Unclassified).
	classLevel := security.ClassificationUnclassified
	if req.Classification != "" {
		parsed, err := security.ParseClassification(string(req.Classification))
		if err == nil {
			classLevel = parsed.Level
		}
	}

	// Use RouteQueryDetailed for a full routing decision.
	decision := router.RouteQueryDetailed(req.Query, classLevel, nil)

	tierName := decision.Tier.String()

	resp := RoutingDecideResponse{
		Tier:      tierName,
		ModelName: tierModelName(tierName),
		Explanation: RoutingExplanation{
			Complexity: decision.Complexity.String(),
			QueryType:  decision.QueryType.String(),
			Reason:     decision.Reason,
		},
		EstimatedCostCents: decision.EstimatedCostCents,
		IsAutoRouted:       decision.IsAutoRouted,
	}

	log.Printf("[AUDIT] routing_decide | user=%s tier=%s complexity=%s query_len=%d",
		httputil.SanitizeLogValue(userID), tierName, decision.Complexity.String(), len(req.Query))

	httputil.WriteJSON(w, http.StatusOK, resp)
}

// handleRoutingAnalytics handles GET /api/v1/routing/analytics.
// Returns routing analytics for the specified period.
func (svc *Service) handleRoutingAnalytics(w http.ResponseWriter, r *http.Request) {
	period := r.URL.Query().Get("period")
	if period == "" {
		period = "24h"
	}

	// Validate period format (accept common durations).
	validPeriods := map[string]bool{
		"1h": true, "6h": true, "12h": true, "24h": true, "7d": true, "30d": true,
	}
	if !validPeriods[period] {
		period = "24h" // fall back to default for unrecognized periods
	}

	stats := svc.stats.GetRoutingStats()

	tierDist := map[string]int64{
		"Cache": stats.CacheHits,
		"Local": stats.LocalRequests,
		"Cloud": stats.CloudRequests,
	}

	resp := RoutingAnalyticsResponse{
		Period:           period,
		TotalDecisions:   stats.TotalRequests,
		TierDistribution: tierDist,
		TotalCostCents:   stats.TotalCostCents,
		AvgLatencyMs: map[string]float64{
			"Cache": float64(router.TierCache.TypicalLatencyMs()),
			"Local": float64(router.TierLocal.TypicalLatencyMs()),
			"Cloud": float64(router.TierCloud.TypicalLatencyMs()),
		},
	}

	httputil.WriteJSON(w, http.StatusOK, resp)
}

// handleRoutingHealth handles GET /api/v1/routing/health.
// Returns the health status of all routing providers.
func (svc *Service) handleRoutingHealth(w http.ResponseWriter, r *http.Request) {
	now := time.Now()

	// Build provider list with defaults (all healthy / closed circuit breaker).
	providers := []ProviderHealth{
		{Tier: "Local", State: "closed", LastCheck: now, AvgLatencyMs: float64(router.TierLocal.TypicalLatencyMs()), LatencyEstimated: true},
		{Tier: "Haiku", State: "closed", LastCheck: now, AvgLatencyMs: float64(router.TierHaiku.TypicalLatencyMs()), LatencyEstimated: true},
		{Tier: "Sonnet", State: "closed", LastCheck: now, AvgLatencyMs: float64(router.TierSonnet.TypicalLatencyMs()), LatencyEstimated: true},
		{Tier: "Opus", State: "closed", LastCheck: now, AvgLatencyMs: float64(router.TierOpus.TypicalLatencyMs()), LatencyEstimated: true},
	}

	// Apply any health overrides.
	for i := range providers {
		if override, ok := svc.routingState.getHealthOverride(providers[i].Tier); ok {
			providers[i].State = override
		}
	}

	httputil.WriteJSON(w, http.StatusOK, RoutingHealthResponse{Providers: providers})
}

// handleRoutingHealthOverride handles PUT /api/v1/routing/health/override.
// Allows manual override of a provider's circuit-breaker state.
func (svc *Service) handleRoutingHealthOverride(w http.ResponseWriter, r *http.Request) {
	userID := httputil.GetUserID(r)

	// Limit request body size to prevent DoS.
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodySize)

	var req RoutingHealthOverrideRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidBody(err))
		return
	}

	if !validTierNames[req.Tier] {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("tier",
			fmt.Sprintf("unrecognized tier %q; valid tiers: Local, Haiku, Sonnet, Opus, Cloud, Cache, Auto, GPT-4o", req.Tier)))
		return
	}

	if !validHealthStates[req.State] {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("state",
			fmt.Sprintf("unrecognized state %q; valid states: closed, open, half-open", req.State)))
		return
	}

	svc.routingState.setHealthOverride(req.Tier, req.State)

	log.Printf("[AUDIT] routing_health_override | user=%s tier=%s state=%s", userID, req.Tier, req.State)

	httputil.WriteJSON(w, http.StatusOK, RoutingHealthOverrideResponse{Success: true})
}

// handleRoutingConfig handles GET /api/v1/routing/config.
// Returns the current user's routing preferences.
func (svc *Service) handleRoutingConfig(w http.ResponseWriter, r *http.Request) {
	userID := httputil.GetUserID(r)
	cfg := svc.routingState.getUserConfig(userID)

	httputil.WriteJSON(w, http.StatusOK, RoutingConfigResponse{
		SliderPosition:   cfg.SliderPosition,
		EnabledTiers:     cfg.EnabledTiers,
		DailyBudgetCents: cfg.DailyBudgetCents,
		ParanoidMode:     svc.paranoidGet(),
	})
}

// handleRoutingConfigUpdate handles PUT /api/v1/routing/config.
// Updates the current user's routing preferences.
func (svc *Service) handleRoutingConfigUpdate(w http.ResponseWriter, r *http.Request) {
	userID := httputil.GetUserID(r)

	// Limit request body size to prevent DoS.
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodySize)

	var req RoutingConfigUpdateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidBody(err))
		return
	}

	// Load existing config as base.
	cfg := svc.routingState.getUserConfig(userID)

	// Apply updates with validation.
	if req.SliderPosition != nil {
		sp := *req.SliderPosition
		if sp < 0.0 || sp > 1.0 {
			httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("slider_position",
				"must be between 0.0 and 1.0"))
			return
		}
		cfg.SliderPosition = sp
	}

	if req.EnabledTiers != nil {
		for _, t := range req.EnabledTiers {
			if !validTierNames[t] {
				httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("enabled_tiers",
					fmt.Sprintf("unrecognized tier %q", t)))
				return
			}
		}
		cfg.EnabledTiers = req.EnabledTiers
	}

	if req.DailyBudgetCents != nil {
		if *req.DailyBudgetCents < 0 {
			httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("daily_budget_cents",
				"must be >= 0"))
			return
		}
		cfg.DailyBudgetCents = *req.DailyBudgetCents
	}

	svc.routingState.setUserConfig(userID, cfg)

	// Handle paranoid mode toggle (not an admin-only operation).
	if req.ParanoidMode != nil {
		svc.paranoidSet(*req.ParanoidMode)
		log.Printf("[AUDIT] paranoid_mode_toggle | user=%s paranoid=%v", userID, *req.ParanoidMode)
	}

	paranoidMode := svc.paranoidGet()

	log.Printf("[AUDIT] routing_config_update | user=%s slider=%.2f tiers=%v budget=%.2f paranoid=%v",
		userID, cfg.SliderPosition, cfg.EnabledTiers, cfg.DailyBudgetCents, paranoidMode)

	httputil.WriteJSON(w, http.StatusOK, RoutingConfigUpdateResponse{
		Success: true,
		Config: RoutingConfigResponse{
			SliderPosition:   cfg.SliderPosition,
			EnabledTiers:     cfg.EnabledTiers,
			DailyBudgetCents: cfg.DailyBudgetCents,
			ParanoidMode:     paranoidMode,
		},
	})
}

// =============================================================================
// ROUTE EXPLAIN (dry-run)
// =============================================================================

// handleRouteExplain handles GET /v1/route/explain.
// Accepts the same params as a chat request via query string and returns a
// dry-run routing explanation. No actual routing or model invocation occurs.
func (svc *Service) handleRouteExplain(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query().Get("query")
	if query == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("query", "query parameter is required"))
		return
	}

	classificationStr := r.URL.Query().Get("classification")
	if classificationStr != "" && !IsValidClassification(classificationStr) {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("classification",
			fmt.Sprintf("invalid classification level %q; valid levels: UNCLASSIFIED, CUI, FOUO, SECRET, TOP_SECRET",
				classificationStr)))
		return
	}

	// Parse classification (default: Unclassified).
	classLevel := security.ClassificationUnclassified
	if classificationStr != "" {
		parsed, err := security.ParseClassification(classificationStr)
		if err == nil {
			classLevel = parsed.Level
		}
	}

	// Parse optional latency budget.
	latencyBudget := 0
	if lb := r.URL.Query().Get("latency_budget_ms"); lb != "" {
		if _, err := fmt.Sscanf(lb, "%d", &latencyBudget); err != nil {
			httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("latency_budget_ms", "must be an integer"))
			return
		}
	}

	// Make the routing decision (dry-run only).
	decision := router.RouteQueryDetailed(query, classLevel, nil)

	// If latency budget is set and the chosen tier exceeds it, note in reasoning.
	reasoning := decision.Reason
	if latencyBudget > 0 {
		tierLatency := int(decision.Tier.TypicalLatencyMs())
		if tierLatency > latencyBudget {
			reasoning += fmt.Sprintf(" (WARNING: tier latency %dms exceeds budget %dms)", tierLatency, latencyBudget)
		}
	}

	resp := RouteExplainResponse{
		ChosenTier:      decision.Tier.String(),
		Reasoning:       reasoning,
		Classification:  classLevel.String(),
		ComplexityScore: decision.Complexity.String(),
		LatencyBudget:   latencyBudget,
		QueryType:       decision.QueryType.String(),
		EstimatedCost:   decision.EstimatedCostCents,
	}

	httputil.WriteJSON(w, http.StatusOK, resp)
}

// =============================================================================
// ROUTING EXPLAIN (POST — W10: Routing Explainability)
// =============================================================================

// allTiers is the ordered list of available tiers for the explain endpoint.
var allTiers = []router.Tier{
	router.TierCache,
	router.TierLocal,
	router.TierHaiku,
	router.TierSonnet,
	router.TierOpus,
	router.TierGpt4o,
}

// handleRoutingExplain handles POST /api/v1/routing/explain.
// Accepts a prompt and optional model_preference, runs the routing decision
// engine in dry-run mode, and returns a structured explanation of why a
// particular model was selected, along with alternatives and decision factors.
func (svc *Service) handleRoutingExplain(w http.ResponseWriter, r *http.Request) {
	userID := httputil.GetUserID(r)

	// Limit request body size to prevent DoS.
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodySize)

	var req RoutingExplainRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidBody(err))
		return
	}

	if strings.TrimSpace(req.Prompt) == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("prompt",
			"prompt is required and must not be empty"))
		return
	}

	// Run routing decision (unclassified, dry-run only).
	decision := router.RouteQueryDetailed(req.Prompt, security.ClassificationUnclassified, nil)

	selectedTier := decision.Tier
	selectedModel := tierModelName(selectedTier.String())

	// If the user expressed a model preference, check if it matches a known tier.
	preferenceApplied := false
	if req.ModelPreference != "" {
		for tier, model := range tierToModelMap() {
			if model == req.ModelPreference || tier == req.ModelPreference {
				selectedModel = model
				selectedTier = tierFromName(tier)
				preferenceApplied = true
				break
			}
		}
	}

	// Build reason string.
	reason := decision.Reason
	if preferenceApplied {
		reason = fmt.Sprintf("User preference applied: %s. Original routing: %s",
			req.ModelPreference, decision.Reason)
	}

	// Build alternatives: all tiers except the selected one, with explanations.
	var alternatives []RoutingExplainAlternative
	for _, tier := range allTiers {
		if tier == selectedTier {
			continue
		}
		model := tierModelName(tier.String())
		altReason := buildAlternativeReason(tier, selectedTier)
		alternatives = append(alternatives, RoutingExplainAlternative{
			Model:  model,
			Reason: altReason,
		})
	}

	// Build available model list.
	availableModels := make([]string, 0, len(allTiers))
	for _, tier := range allTiers {
		availableModels = append(availableModels, tierModelName(tier.String()))
	}

	resp := RoutingExplainResponse{
		SelectedModel: selectedModel,
		Reason:        reason,
		Alternatives:  alternatives,
		Factors: RoutingExplainFactors{
			PromptLength:    len(req.Prompt),
			TaskType:        decision.QueryType.String(),
			Complexity:      decision.Complexity.String(),
			AvailableModels: availableModels,
		},
	}

	log.Printf("[AUDIT] routing_explain | user=%s selected=%s complexity=%s type=%s prompt_len=%d",
		httputil.SanitizeLogValue(userID), selectedModel,
		decision.Complexity.String(), decision.QueryType.String(), len(req.Prompt))

	httputil.WriteJSON(w, http.StatusOK, resp)
}

// tierToModelMap returns a map of tier name -> model name for preference matching.
func tierToModelMap() map[string]string {
	m := make(map[string]string, len(allTiers))
	for _, tier := range allTiers {
		m[tier.String()] = tierModelName(tier.String())
	}
	return m
}

// tierFromName converts a tier name string back to a Tier value.
func tierFromName(name string) router.Tier {
	switch name {
	case "Cache":
		return router.TierCache
	case "Local":
		return router.TierLocal
	case "Auto", "Cloud":
		return router.TierCloud
	case "Haiku":
		return router.TierHaiku
	case "Sonnet":
		return router.TierSonnet
	case "Opus":
		return router.TierOpus
	case "GPT-4o":
		return router.TierGpt4o
	default:
		return router.TierLocal
	}
}

// buildAlternativeReason explains why an alternative tier was not chosen relative
// to the selected tier.
func buildAlternativeReason(alt, selected router.Tier) string {
	if alt.Order() < selected.Order() {
		// Alternative is cheaper/faster but less capable
		return fmt.Sprintf("Faster and cheaper (%dms, %.2f\u00a2/1K input) but may lack capability for this query",
			alt.TypicalLatencyMs(), alt.InputCostPer1K())
	}
	// Alternative is more capable but slower/costlier
	return fmt.Sprintf("Higher quality (%dms, %.2f\u00a2/1K input) but slower and more expensive",
		alt.TypicalLatencyMs(), alt.InputCostPer1K())
}
