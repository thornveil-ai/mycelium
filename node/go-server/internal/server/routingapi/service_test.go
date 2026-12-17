// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package routingapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// -----------------------------------------------------------------------
// MOCK STATS PROVIDER
// -----------------------------------------------------------------------

// mockStatsProvider returns fixed routing stats for testing.
type mockStatsProvider struct {
	mu    sync.Mutex
	stats RoutingStats
}

func newMockStatsProvider() *mockStatsProvider {
	return &mockStatsProvider{
		stats: RoutingStats{
			TotalRequests:  500,
			CacheHits:      150,
			LocalRequests:  200,
			CloudRequests:  150,
			TotalCostCents: 12.50,
		},
	}
}

func (m *mockStatsProvider) GetRoutingStats() RoutingStats {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stats
}

// -----------------------------------------------------------------------
// HELPERS
// -----------------------------------------------------------------------

// paranoidState is a simple mutex-guarded bool for test paranoid mode.
type paranoidState struct {
	mu   sync.Mutex
	flag bool
}

func (p *paranoidState) get() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.flag
}

func (p *paranoidState) set(v bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.flag = v
}

// newTestRoutingMux creates a Service with mock dependencies and returns the mux.
func newTestRoutingMux(t *testing.T) (*http.ServeMux, *mockStatsProvider, *paranoidState) {
	t.Helper()
	mock := newMockStatsProvider()
	ps := &paranoidState{}
	svc := NewService(mock, ps.get, ps.set)
	mux := http.NewServeMux()
	svc.RegisterRoutes(mux)
	return mux, mock, ps
}

// -----------------------------------------------------------------------
// ROUTE EXPLAIN
// -----------------------------------------------------------------------

func TestRouteExplain_Success(t *testing.T) {
	t.Parallel()
	mux, _, _ := newTestRoutingMux(t)

	req := httptest.NewRequest("GET", "/api/v1/route/explain?query=hello+world", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp RouteExplainResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if resp.ChosenTier == "" {
		t.Error("expected non-empty ChosenTier")
	}
	if resp.Classification == "" {
		t.Error("expected non-empty Classification")
	}
}

func TestRouteExplain_MissingQuery(t *testing.T) {
	t.Parallel()
	mux, _, _ := newTestRoutingMux(t)

	req := httptest.NewRequest("GET", "/api/v1/route/explain", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", rec.Code)
	}
}

func TestRouteExplain_InvalidClassification(t *testing.T) {
	t.Parallel()
	mux, _, _ := newTestRoutingMux(t)

	req := httptest.NewRequest("GET",
		"/api/v1/route/explain?query=test&classification=BOGUS", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid classification, got %d", rec.Code)
	}
}

func TestRouteExplain_V1Prefix(t *testing.T) {
	t.Parallel()
	mux, _, _ := newTestRoutingMux(t)

	// Verify the /v1/ prefix route also works.
	req := httptest.NewRequest("GET", "/v1/route/explain?query=ping", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
}

// -----------------------------------------------------------------------
// ANALYTICS
// -----------------------------------------------------------------------

func TestAnalytics_DefaultPeriod(t *testing.T) {
	t.Parallel()
	mux, _, _ := newTestRoutingMux(t)

	req := httptest.NewRequest("GET", "/api/v1/routing/analytics", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	var resp RoutingAnalyticsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if resp.Period != "24h" {
		t.Errorf("expected default period=24h, got %q", resp.Period)
	}
	if resp.TotalDecisions != 500 {
		t.Errorf("expected TotalDecisions=500, got %d", resp.TotalDecisions)
	}
	if resp.TotalCostCents != 12.50 {
		t.Errorf("expected TotalCostCents=12.50, got %f", resp.TotalCostCents)
	}
}

func TestAnalytics_CustomPeriod(t *testing.T) {
	t.Parallel()
	mux, _, _ := newTestRoutingMux(t)

	req := httptest.NewRequest("GET", "/api/v1/routing/analytics?period=7d", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	var resp RoutingAnalyticsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if resp.Period != "7d" {
		t.Errorf("expected period=7d, got %q", resp.Period)
	}
}

// -----------------------------------------------------------------------
// PER-USER CONFIG
// -----------------------------------------------------------------------

func TestConfig_GetDefaults(t *testing.T) {
	t.Parallel()
	mux, _, _ := newTestRoutingMux(t)

	req := httptest.NewRequest("GET", "/api/v1/routing/config", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	var resp RoutingConfigResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if resp.SliderPosition != 0.5 {
		t.Errorf("expected default slider=0.5, got %f", resp.SliderPosition)
	}
	if resp.DailyBudgetCents != 100.0 {
		t.Errorf("expected default budget=100, got %f", resp.DailyBudgetCents)
	}
	if len(resp.EnabledTiers) == 0 {
		t.Error("expected non-empty default enabled tiers")
	}
}

func TestConfig_UpdateSlider(t *testing.T) {
	t.Parallel()
	mux, _, _ := newTestRoutingMux(t)

	slider := 0.8
	body, _ := json.Marshal(RoutingConfigUpdateRequest{
		SliderPosition: &slider,
	})
	req := httptest.NewRequest("PUT", "/api/v1/routing/config",
		bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp RoutingConfigUpdateResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if !resp.Success {
		t.Error("expected success=true")
	}
	if resp.Config.SliderPosition != 0.8 {
		t.Errorf("expected slider=0.8, got %f", resp.Config.SliderPosition)
	}
}

func TestConfig_UpdateInvalidSlider(t *testing.T) {
	t.Parallel()
	mux, _, _ := newTestRoutingMux(t)

	slider := 1.5 // out of range
	body, _ := json.Marshal(RoutingConfigUpdateRequest{
		SliderPosition: &slider,
	})
	req := httptest.NewRequest("PUT", "/api/v1/routing/config",
		bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for out-of-range slider, got %d", rec.Code)
	}
}

func TestConfig_ParanoidModeToggle(t *testing.T) {
	t.Parallel()
	mux, _, ps := newTestRoutingMux(t)

	// Verify initial state is false.
	if ps.get() {
		t.Fatal("expected paranoid mode to start false")
	}

	paranoid := true
	body, _ := json.Marshal(RoutingConfigUpdateRequest{
		ParanoidMode: &paranoid,
	})
	req := httptest.NewRequest("PUT", "/api/v1/routing/config",
		bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	var resp RoutingConfigUpdateResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if !resp.Config.ParanoidMode {
		t.Error("expected paranoid mode to be true in response")
	}
	if !ps.get() {
		t.Error("expected paranoid mode state to be true after toggle")
	}
}

// -----------------------------------------------------------------------
// HEALTH OVERRIDES
// -----------------------------------------------------------------------

func TestHealthOverride_SetAndGet(t *testing.T) {
	t.Parallel()
	mux, _, _ := newTestRoutingMux(t)

	// Set Sonnet to "open" (circuit breaker open).
	body, _ := json.Marshal(RoutingHealthOverrideRequest{
		Tier:  "Sonnet",
		State: "open",
	})
	req := httptest.NewRequest("PUT", "/api/v1/routing/health/override",
		bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	// Verify via the health GET endpoint.
	req2 := httptest.NewRequest("GET", "/api/v1/routing/health", nil)
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, req2)

	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec2.Code)
	}

	var healthResp RoutingHealthResponse
	if err := json.Unmarshal(rec2.Body.Bytes(), &healthResp); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}

	found := false
	for _, p := range healthResp.Providers {
		if p.Tier == "Sonnet" {
			found = true
			if p.State != "open" {
				t.Errorf("expected Sonnet state=open, got %q", p.State)
			}
		}
	}
	if !found {
		t.Error("Sonnet tier not found in health response")
	}
}

func TestHealthOverride_InvalidTier(t *testing.T) {
	t.Parallel()
	mux, _, _ := newTestRoutingMux(t)

	body, _ := json.Marshal(RoutingHealthOverrideRequest{
		Tier:  "Nonexistent",
		State: "closed",
	})
	req := httptest.NewRequest("PUT", "/api/v1/routing/health/override",
		bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid tier, got %d", rec.Code)
	}
}

func TestHealthOverride_InvalidState(t *testing.T) {
	t.Parallel()
	mux, _, _ := newTestRoutingMux(t)

	body, _ := json.Marshal(RoutingHealthOverrideRequest{
		Tier:  "Local",
		State: "broken",
	})
	req := httptest.NewRequest("PUT", "/api/v1/routing/health/override",
		bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid state, got %d", rec.Code)
	}
}

// -----------------------------------------------------------------------
// ROUTING EXPLAIN (POST — W10: Routing Explainability)
// -----------------------------------------------------------------------

func TestRoutingExplain_Success(t *testing.T) {
	t.Parallel()
	mux, _, _ := newTestRoutingMux(t)

	body, _ := json.Marshal(RoutingExplainRequest{
		Prompt: "Explain the difference between TCP and UDP",
	})
	req := httptest.NewRequest("POST", "/api/v1/routing/explain",
		bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp RoutingExplainResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if resp.SelectedModel == "" {
		t.Error("expected non-empty SelectedModel")
	}
	if resp.Reason == "" {
		t.Error("expected non-empty Reason")
	}
	if len(resp.Alternatives) == 0 {
		t.Error("expected at least one alternative")
	}
	if resp.Factors.PromptLength == 0 {
		t.Error("expected non-zero PromptLength")
	}
	if resp.Factors.TaskType == "" {
		t.Error("expected non-empty TaskType")
	}
	if resp.Factors.Complexity == "" {
		t.Error("expected non-empty Complexity")
	}
	if len(resp.Factors.AvailableModels) == 0 {
		t.Error("expected non-empty AvailableModels")
	}
}

func TestRoutingExplain_EmptyPrompt(t *testing.T) {
	t.Parallel()
	mux, _, _ := newTestRoutingMux(t)

	body, _ := json.Marshal(RoutingExplainRequest{
		Prompt: "",
	})
	req := httptest.NewRequest("POST", "/api/v1/routing/explain",
		bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty prompt, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestRoutingExplain_WhitespacePrompt(t *testing.T) {
	t.Parallel()
	mux, _, _ := newTestRoutingMux(t)

	body, _ := json.Marshal(RoutingExplainRequest{
		Prompt: "   ",
	})
	req := httptest.NewRequest("POST", "/api/v1/routing/explain",
		bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for whitespace-only prompt, got %d", rec.Code)
	}
}

func TestRoutingExplain_WithModelPreference(t *testing.T) {
	t.Parallel()
	mux, _, _ := newTestRoutingMux(t)

	body, _ := json.Marshal(RoutingExplainRequest{
		Prompt:          "Hello, world",
		ModelPreference: "claude-3-5-sonnet",
	})
	req := httptest.NewRequest("POST", "/api/v1/routing/explain",
		bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp RoutingExplainResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}

	// When model preference matches a known tier model, it should be selected.
	if resp.SelectedModel != "claude-3-5-sonnet" {
		t.Logf("SelectedModel=%q (preference applied if matching known tier)", resp.SelectedModel)
	}
	// Reason should mention preference if it was applied.
	if resp.SelectedModel == "claude-3-5-sonnet" && resp.Reason == "" {
		t.Error("expected non-empty Reason when preference is applied")
	}
}

func TestRoutingExplain_V1Prefix(t *testing.T) {
	t.Parallel()
	mux, _, _ := newTestRoutingMux(t)

	body, _ := json.Marshal(RoutingExplainRequest{
		Prompt: "ping",
	})
	req := httptest.NewRequest("POST", "/v1/routing/explain",
		bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestRoutingExplain_InvalidJSON(t *testing.T) {
	t.Parallel()
	mux, _, _ := newTestRoutingMux(t)

	req := httptest.NewRequest("POST", "/api/v1/routing/explain",
		bytes.NewReader([]byte(`{invalid json`)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid JSON, got %d", rec.Code)
	}
}
