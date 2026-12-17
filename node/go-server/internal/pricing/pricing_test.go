// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package pricing

import (
	"math"
	"strings"
	"sync"
	"testing"
)

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

func floatEqual(t *testing.T, got, want float64, msg string) {
	t.Helper()
	if math.Abs(got-want) > 1e-9 {
		t.Errorf("%s: got %v, want %v", msg, got, want)
	}
}

// ---------------------------------------------------------------------------
// ModelPricing method tests
// ---------------------------------------------------------------------------

func TestModelPricing_InputCostPer1K(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		input float64 // InputCostPerMillion
		want  float64 // expected cents per 1K
	}{
		{"zero", 0, 0},
		{"haiku", 0.80, 0.08},
		{"sonnet", 3.00, 0.30},
		{"opus", 15.00, 1.50},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := &ModelPricing{InputCostPerMillion: tc.input}
			floatEqual(t, m.InputCostPer1K(), tc.want, "InputCostPer1K")
		})
	}
}

func TestModelPricing_OutputCostPer1K(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		output float64
		want   float64
	}{
		{"zero", 0, 0},
		{"haiku", 4.00, 0.40},
		{"sonnet", 15.00, 1.50},
		{"opus", 75.00, 7.50},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := &ModelPricing{OutputCostPerMillion: tc.output}
			floatEqual(t, m.OutputCostPer1K(), tc.want, "OutputCostPer1K")
		})
	}
}

func TestModelPricing_CalculateCostCents(t *testing.T) {
	t.Parallel()
	// Using Claude 3.5 Sonnet pricing: $3/M input, $15/M output
	// That's 0.30 cents/1K input, 1.50 cents/1K output.
	m := &ModelPricing{
		ModelID:              "claude-3-5-sonnet-20241022",
		InputCostPerMillion:  3.00,
		OutputCostPerMillion: 15.00,
	}

	tests := []struct {
		name         string
		inputTokens  uint32
		outputTokens uint32
		wantCents    float64
	}{
		{"zero tokens", 0, 0, 0},
		{"input only 1K", 1000, 0, 0.30},
		{"output only 1K", 0, 1000, 1.50},
		{"1K each", 1000, 1000, 1.80},
		{"10K input, 2K output", 10_000, 2_000, 6.00},
		{"single token", 1, 0, 0.0003},
		{"max uint32", math.MaxUint32, math.MaxUint32, func() float64 {
			tokens := float64(math.MaxUint32)
			return (tokens/1000)*0.30 + (tokens/1000)*1.50
		}()},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := m.CalculateCostCents(tc.inputTokens, tc.outputTokens)
			floatEqual(t, got, tc.wantCents, "CalculateCostCents")
		})
	}
}

func TestModelPricing_CalculateCostCents_FreeModel(t *testing.T) {
	t.Parallel()
	m := &ModelPricing{
		ModelID:              "llama3",
		InputCostPerMillion:  0,
		OutputCostPerMillion: 0,
	}
	got := m.CalculateCostCents(50_000, 10_000)
	floatEqual(t, got, 0, "free model should cost zero")
}

// ---------------------------------------------------------------------------
// PricingTable tests
// ---------------------------------------------------------------------------

func TestNewPricingTable_Empty(t *testing.T) {
	t.Parallel()
	pt := NewPricingTable()
	if pt == nil {
		t.Fatal("NewPricingTable returned nil")
	}
	models := pt.AllModels()
	if len(models) != 0 {
		t.Errorf("new table should be empty, got %d models", len(models))
	}
}

func TestPricingTable_AddModel_And_GetPricing(t *testing.T) {
	t.Parallel()
	pt := NewPricingTable()
	model := &ModelPricing{
		ModelID:              "test-model",
		DisplayName:          "Test Model",
		Provider:             "TestProvider",
		InputCostPerMillion:  1.00,
		OutputCostPerMillion: 5.00,
	}
	pt.AddModel(model)

	got := pt.GetPricing("test-model")
	if got == nil {
		t.Fatal("GetPricing returned nil for added model")
	}
	if got.DisplayName != "Test Model" {
		t.Errorf("DisplayName = %q, want %q", got.DisplayName, "Test Model")
	}
	if got.Provider != "TestProvider" {
		t.Errorf("Provider = %q, want %q", got.Provider, "TestProvider")
	}
}

func TestPricingTable_GetPricing_CaseInsensitive(t *testing.T) {
	t.Parallel()
	pt := NewPricingTable()
	pt.AddModel(&ModelPricing{
		ModelID:              "Claude-Model",
		InputCostPerMillion:  1.0,
		OutputCostPerMillion: 2.0,
	})

	tests := []struct {
		lookup string
	}{
		{"claude-model"},
		{"CLAUDE-MODEL"},
		{"Claude-Model"},
		{"claude-MODEL"},
	}
	for _, tc := range tests {
		t.Run(tc.lookup, func(t *testing.T) {
			if pt.GetPricing(tc.lookup) == nil {
				t.Errorf("GetPricing(%q) returned nil", tc.lookup)
			}
		})
	}
}

func TestPricingTable_GetPricing_PartialMatch(t *testing.T) {
	t.Parallel()
	pt := NewPricingTable()
	pt.AddModel(&ModelPricing{
		ModelID:     "claude-3-5-sonnet-20241022",
		DisplayName: "Claude 3.5 Sonnet",
	})

	// The key stored is "claude-3-5-sonnet-20241022".
	// Lookup "claude-3-5-sonnet" -> partial match because key contains query.
	got := pt.GetPricing("claude-3-5-sonnet")
	if got == nil {
		t.Fatal("partial match failed for prefix substring")
	}
	if got.DisplayName != "Claude 3.5 Sonnet" {
		t.Errorf("wrong model returned: %q", got.DisplayName)
	}
}

func TestPricingTable_GetPricing_UnknownModel(t *testing.T) {
	t.Parallel()
	pt := NewPricingTable()
	got := pt.GetPricing("nonexistent-model-xyz")
	if got != nil {
		t.Error("expected nil for unknown model")
	}
}

func TestPricingTable_AddModel_Overwrite(t *testing.T) {
	t.Parallel()
	pt := NewPricingTable()
	pt.AddModel(&ModelPricing{
		ModelID:             "my-model",
		InputCostPerMillion: 1.00,
	})
	pt.AddModel(&ModelPricing{
		ModelID:             "my-model",
		InputCostPerMillion: 99.00,
	})
	got := pt.GetPricing("my-model")
	if got == nil {
		t.Fatal("GetPricing returned nil after overwrite")
	}
	floatEqual(t, got.InputCostPerMillion, 99.00, "overwritten InputCostPerMillion")
}

func TestPricingTable_GetModelCost(t *testing.T) {
	t.Parallel()
	pt := NewPricingTable()
	pt.AddModel(&ModelPricing{
		ModelID:              "test",
		InputCostPerMillion:  10.00,
		OutputCostPerMillion: 50.00,
	})

	// 1K input = 1.00 cents, 1K output = 5.00 cents -> total 6.00
	got := pt.GetModelCost("test", 1000, 1000)
	floatEqual(t, got, 6.00, "GetModelCost for known model")
}

func TestPricingTable_GetModelCost_UnknownModel(t *testing.T) {
	t.Parallel()
	pt := NewPricingTable()
	got := pt.GetModelCost("unknown", 1000, 1000)
	floatEqual(t, got, 0.0, "unknown model should return 0")
}

func TestPricingTable_AllModels(t *testing.T) {
	t.Parallel()
	pt := NewPricingTable()
	pt.AddModel(&ModelPricing{ModelID: "a"})
	pt.AddModel(&ModelPricing{ModelID: "b"})
	pt.AddModel(&ModelPricing{ModelID: "c"})

	models := pt.AllModels()
	if len(models) != 3 {
		t.Errorf("AllModels returned %d, want 3", len(models))
	}
}

func TestPricingTable_ConcurrentAccess(t *testing.T) {
	t.Parallel()
	pt := NewPricingTable()
	pt.AddModel(&ModelPricing{
		ModelID:              "concurrent-model",
		InputCostPerMillion:  1.0,
		OutputCostPerMillion: 2.0,
	})

	var wg sync.WaitGroup
	const goroutines = 50

	// Concurrent reads
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = pt.GetPricing("concurrent-model")
			_ = pt.GetModelCost("concurrent-model", 1000, 500)
			_ = pt.AllModels()
		}()
	}

	// Concurrent writes
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			pt.AddModel(&ModelPricing{
				ModelID:              "concurrent-model",
				InputCostPerMillion:  float64(n),
				OutputCostPerMillion: float64(n * 2),
			})
		}(i)
	}

	wg.Wait()

	// Verify the table is still functional after concurrent access.
	got := pt.GetPricing("concurrent-model")
	if got == nil {
		t.Fatal("model nil after concurrent access")
	}
}

// ---------------------------------------------------------------------------
// DefaultPricingTable tests
// ---------------------------------------------------------------------------

func TestDefaultPricingTable_NotNil(t *testing.T) {
	t.Parallel()
	pt := DefaultPricingTable()
	if pt == nil {
		t.Fatal("DefaultPricingTable returned nil")
	}
}

func TestDefaultPricingTable_KnownModels(t *testing.T) {
	t.Parallel()
	pt := DefaultPricingTable()

	tests := []struct {
		modelID         string
		wantDisplay     string
		wantProvider    string
		wantInputPerM   float64
		wantOutputPerM  float64
	}{
		{"claude-3-haiku-20240307", "Claude 3 Haiku", "Anthropic", 0.25, 1.25},
		{"claude-3-5-haiku-20241022", "Claude 3.5 Haiku", "Anthropic", 0.80, 4.00},
		{"claude-3-5-sonnet-20241022", "Claude 3.5 Sonnet", "Anthropic", 3.00, 15.00},
		{"claude-3-opus-20240229", "Claude 3 Opus", "Anthropic", 15.00, 75.00},
		{"claude-opus-4-5-20251101", "Claude Opus 4.5", "Anthropic", 15.00, 75.00},
		{"haiku", "Claude 3.5 Haiku", "Anthropic", 0.80, 4.00},
		{"sonnet", "Claude 3.5 Sonnet", "Anthropic", 3.00, 15.00},
		{"opus", "Claude Opus 4.5", "Anthropic", 15.00, 75.00},
		{"gpt-4o", "GPT-4o", "OpenAI", 2.50, 10.00},
		{"gpt-4o-mini", "GPT-4o Mini", "OpenAI", 0.15, 0.60},
		{"openrouter/auto", "OpenRouter Auto", "OpenRouter", 0.30, 1.50},
		{"auto", "OpenRouter Auto", "OpenRouter", 0.30, 1.50},
		{"cloud", "OpenRouter Auto", "OpenRouter", 0.30, 1.50},
	}
	for _, tc := range tests {
		t.Run(tc.modelID, func(t *testing.T) {
			p := pt.GetPricing(tc.modelID)
			if p == nil {
				t.Fatalf("GetPricing(%q) returned nil", tc.modelID)
			}
			if p.DisplayName != tc.wantDisplay {
				t.Errorf("DisplayName = %q, want %q", p.DisplayName, tc.wantDisplay)
			}
			if p.Provider != tc.wantProvider {
				t.Errorf("Provider = %q, want %q", p.Provider, tc.wantProvider)
			}
			floatEqual(t, p.InputCostPerMillion, tc.wantInputPerM, "InputCostPerMillion")
			floatEqual(t, p.OutputCostPerMillion, tc.wantOutputPerM, "OutputCostPerMillion")
		})
	}
}

func TestDefaultPricingTable_LocalModelsFree(t *testing.T) {
	t.Parallel()
	pt := DefaultPricingTable()
	locals := []string{
		"llama3", "llama3.1", "qwen2.5-coder", "codellama",
		"deepseek-coder", "mistral", "mixtral", "phi3", "gemma2",
	}
	for _, name := range locals {
		t.Run(name, func(t *testing.T) {
			p := pt.GetPricing(name)
			if p == nil {
				t.Fatalf("GetPricing(%q) returned nil", name)
			}
			if p.Provider != "Local" {
				t.Errorf("Provider = %q, want %q", p.Provider, "Local")
			}
			floatEqual(t, p.InputCostPerMillion, 0, "input should be free")
			floatEqual(t, p.OutputCostPerMillion, 0, "output should be free")

			cost := pt.GetModelCost(name, 100_000, 50_000)
			floatEqual(t, cost, 0, "local model cost should be zero")
		})
	}
}

func TestDefaultPricingTable_AllModels_Count(t *testing.T) {
	t.Parallel()
	pt := DefaultPricingTable()
	models := pt.AllModels()
	// 5 Claude full IDs + 3 aliases + 2 OpenAI + 3 router + 9 local = 22
	if len(models) < 20 {
		t.Errorf("expected at least 20 models in default table, got %d", len(models))
	}
}

// ---------------------------------------------------------------------------
// FormatCost tests
// ---------------------------------------------------------------------------

func TestFormatCost(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		cents float64
		want  string
	}{
		{"zero", 0, "free"},
		{"sub penny", 0.0005, "$0.000005"},   // 0.0005 cents = $0.000005
		{"sub dollar", 0.50, "$0.005000"},     // 0.50 cents = $0.005, < $0.01 -> %.6f
		{"exactly one dollar", 100.0, "$1.00"}, // 100 cents = $1.00
		{"several dollars", 350.0, "$3.50"},
		{"tiny fraction", 0.001, "$0.000010"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := FormatCost(tc.cents)
			if got != tc.want {
				t.Errorf("FormatCost(%v) = %q, want %q", tc.cents, got, tc.want)
			}
		})
	}
}

func TestFormatCost_BranchBoundaries(t *testing.T) {
	t.Parallel()
	// dollars < 0.01 branch: cents < 1.0
	got := FormatCost(0.999)
	if !strings.HasPrefix(got, "$0.00") {
		t.Errorf("expected $0.00xx format for 0.999 cents, got %q", got)
	}

	// dollars >= 0.01 and < 1.0 branch: 1.0 <= cents < 100.0
	got = FormatCost(1.0)
	if !strings.HasPrefix(got, "$0.") {
		t.Errorf("expected $0.xxxx format for 1.0 cents, got %q", got)
	}

	// dollars >= 1.0 branch: cents >= 100.0
	got = FormatCost(100.0)
	if got != "$1.00" {
		t.Errorf("expected $1.00 for 100 cents, got %q", got)
	}
}

// ---------------------------------------------------------------------------
// FormatCostCents tests
// ---------------------------------------------------------------------------

func TestFormatCostCents(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		cents float64
		want  string
	}{
		{"zero", 0, "free"},
		{"tiny", 0.005, "0.0050 cents"},
		{"sub-cent", 0.123, "0.123 cents"},
		{"over one cent", 1.50, "1.50 cents"},
		{"large", 99.99, "99.99 cents"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := FormatCostCents(tc.cents)
			if got != tc.want {
				t.Errorf("FormatCostCents(%v) = %q, want %q", tc.cents, got, tc.want)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// LoadPricingFromConfig tests
// ---------------------------------------------------------------------------

func TestLoadPricingFromConfig_NilConfig(t *testing.T) {
	t.Parallel()
	pt := LoadPricingFromConfig(nil)
	if pt == nil {
		t.Fatal("expected non-nil table from nil config")
	}
	// Should still have default models.
	if pt.GetPricing("haiku") == nil {
		t.Error("default models missing when config is nil")
	}
}

func TestLoadPricingFromConfig_EmptyModels(t *testing.T) {
	t.Parallel()
	cfg := &PricingConfig{Models: map[string]PricingConfigEntry{}}
	pt := LoadPricingFromConfig(cfg)
	if pt.GetPricing("sonnet") == nil {
		t.Error("default models missing with empty config")
	}
}

func TestLoadPricingFromConfig_Override(t *testing.T) {
	t.Parallel()
	cfg := &PricingConfig{
		Models: map[string]PricingConfigEntry{
			"haiku": {
				DisplayName:          "Custom Haiku",
				Provider:             "CustomProvider",
				InputCostPerMillion:  99.99,
				OutputCostPerMillion: 199.99,
			},
		},
	}
	pt := LoadPricingFromConfig(cfg)
	p := pt.GetPricing("haiku")
	if p == nil {
		t.Fatal("overridden model not found")
	}
	if p.DisplayName != "Custom Haiku" {
		t.Errorf("DisplayName = %q, want %q", p.DisplayName, "Custom Haiku")
	}
	floatEqual(t, p.InputCostPerMillion, 99.99, "overridden input cost")
	floatEqual(t, p.OutputCostPerMillion, 199.99, "overridden output cost")
}

func TestLoadPricingFromConfig_AddNew(t *testing.T) {
	t.Parallel()
	cfg := &PricingConfig{
		Models: map[string]PricingConfigEntry{
			"custom-model-v1": {
				DisplayName:          "Custom Model v1",
				Provider:             "CustomCo",
				InputCostPerMillion:  0.50,
				OutputCostPerMillion: 2.50,
			},
		},
	}
	pt := LoadPricingFromConfig(cfg)

	// New model should be findable.
	p := pt.GetPricing("custom-model-v1")
	if p == nil {
		t.Fatal("custom model not found")
	}
	floatEqual(t, p.InputCostPerMillion, 0.50, "custom input cost")

	// Default models should still exist.
	if pt.GetPricing("sonnet") == nil {
		t.Error("defaults lost after adding custom model")
	}
}

// ---------------------------------------------------------------------------
// Tier functions tests
// ---------------------------------------------------------------------------

func TestTierInputCostPer1K(t *testing.T) {
	t.Parallel()
	tests := []struct {
		tier TierName
		want float64
	}{
		{TierCache, 0},
		{TierLocal, 0},
		{TierAuto, 0.03},   // 0.30 / 10
		{TierHaiku, 0.08},  // 0.80 / 10
		{TierSonnet, 0.30}, // 3.00 / 10
		{TierOpus, 1.50},   // 15.00 / 10
		{TierGpt4o, 0.25},  // 2.50 / 10
	}
	for _, tc := range tests {
		t.Run(string(tc.tier), func(t *testing.T) {
			got := TierInputCostPer1K(tc.tier)
			floatEqual(t, got, tc.want, "TierInputCostPer1K")
		})
	}
}

func TestTierOutputCostPer1K(t *testing.T) {
	t.Parallel()
	tests := []struct {
		tier TierName
		want float64
	}{
		{TierCache, 0},
		{TierLocal, 0},
		{TierAuto, 0.15},   // 1.50 / 10
		{TierHaiku, 0.40},  // 4.00 / 10
		{TierSonnet, 1.50}, // 15.00 / 10
		{TierOpus, 7.50},   // 75.00 / 10
		{TierGpt4o, 1.00},  // 10.00 / 10
	}
	for _, tc := range tests {
		t.Run(string(tc.tier), func(t *testing.T) {
			got := TierOutputCostPer1K(tc.tier)
			floatEqual(t, got, tc.want, "TierOutputCostPer1K")
		})
	}
}

func TestTierCostPer1K_UnknownTier(t *testing.T) {
	t.Parallel()
	floatEqual(t, TierInputCostPer1K("nonexistent"), 0, "unknown tier input")
	floatEqual(t, TierOutputCostPer1K("nonexistent"), 0, "unknown tier output")
}

// ---------------------------------------------------------------------------
// GlobalTable tests
// ---------------------------------------------------------------------------

func TestGlobalTable_NotNil(t *testing.T) {
	gt := GlobalTable()
	if gt == nil {
		t.Fatal("GlobalTable returned nil")
	}
}

func TestGlobalTable_HasDefaults(t *testing.T) {
	gt := GlobalTable()
	if gt.GetPricing("sonnet") == nil {
		t.Error("GlobalTable missing default sonnet model")
	}
}

func TestSetGlobalTable(t *testing.T) {
	original := GlobalTable()
	defer SetGlobalTable(original) // restore after test

	custom := NewPricingTable()
	custom.AddModel(&ModelPricing{
		ModelID:              "custom-global",
		DisplayName:          "Custom Global",
		InputCostPerMillion:  42.00,
		OutputCostPerMillion: 84.00,
	})
	SetGlobalTable(custom)

	got := globalTable.GetPricing("custom-global")
	if got == nil {
		t.Fatal("SetGlobalTable did not update the global table")
	}
	floatEqual(t, got.InputCostPerMillion, 42.00, "custom global input cost")
}

// ---------------------------------------------------------------------------
// Integration / end-to-end cost calculation tests
// ---------------------------------------------------------------------------

func TestEndToEnd_SonnetCostScenario(t *testing.T) {
	t.Parallel()
	// Scenario: Sonnet processes 5K input tokens and 2K output tokens.
	// Input: 3.00 $/M => 0.30 cents/1K => 5 * 0.30 = 1.50 cents
	// Output: 15.00 $/M => 1.50 cents/1K => 2 * 1.50 = 3.00 cents
	// Total: 4.50 cents
	pt := DefaultPricingTable()
	cost := pt.GetModelCost("claude-3-5-sonnet-20241022", 5000, 2000)
	floatEqual(t, cost, 4.50, "Sonnet 5K/2K cost")

	formatted := FormatCost(cost)
	if formatted != "$0.0450" {
		t.Errorf("FormatCost = %q, want %q", formatted, "$0.0450")
	}

	formattedCents := FormatCostCents(cost)
	if formattedCents != "4.50 cents" {
		t.Errorf("FormatCostCents = %q, want %q", formattedCents, "4.50 cents")
	}
}

func TestEndToEnd_OpusLargeConversation(t *testing.T) {
	t.Parallel()
	// Scenario: Opus processes 100K input, 20K output.
	// Input: 15.00 $/M => 1.50 cents/1K => 100 * 1.50 = 150.00 cents
	// Output: 75.00 $/M => 7.50 cents/1K => 20 * 7.50 = 150.00 cents
	// Total: 300.00 cents = $3.00
	pt := DefaultPricingTable()
	cost := pt.GetModelCost("opus", 100_000, 20_000)
	floatEqual(t, cost, 300.00, "Opus 100K/20K cost")

	formatted := FormatCost(cost)
	if formatted != "$3.00" {
		t.Errorf("FormatCost = %q, want %q", formatted, "$3.00")
	}
}

func TestEndToEnd_LocalModelAlwaysFree(t *testing.T) {
	t.Parallel()
	pt := DefaultPricingTable()
	cost := pt.GetModelCost("llama3", math.MaxUint32, math.MaxUint32)
	floatEqual(t, cost, 0, "local model should always be free")

	if FormatCost(cost) != "free" {
		t.Errorf("expected 'free', got %q", FormatCost(cost))
	}
}

// ---------------------------------------------------------------------------
// PricingConfigEntry struct tests
// ---------------------------------------------------------------------------

func TestPricingConfigEntry_Fields(t *testing.T) {
	t.Parallel()
	entry := PricingConfigEntry{
		DisplayName:          "Test",
		Provider:             "Provider",
		InputCostPerMillion:  1.0,
		OutputCostPerMillion: 2.0,
	}
	if entry.DisplayName != "Test" {
		t.Errorf("DisplayName = %q", entry.DisplayName)
	}
	if entry.Provider != "Provider" {
		t.Errorf("Provider = %q", entry.Provider)
	}
}

// ---------------------------------------------------------------------------
// TierName const tests
// ---------------------------------------------------------------------------

func TestTierNameConstants(t *testing.T) {
	t.Parallel()
	// Verify tier name constants match expected string values.
	tests := []struct {
		tier TierName
		want string
	}{
		{TierCache, "cache"},
		{TierLocal, "local"},
		{TierAuto, "auto"},
		{TierHaiku, "haiku"},
		{TierSonnet, "sonnet"},
		{TierOpus, "opus"},
		{TierGpt4o, "gpt-4o"},
	}
	for _, tc := range tests {
		if string(tc.tier) != tc.want {
			t.Errorf("TierName %q != %q", tc.tier, tc.want)
		}
	}
}
