// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
// SPDX-License-Identifier: LicenseRef-Proprietary

package imagegen

import (
	"strings"
	"testing"
)

// =============================================================================
// PARSE INT64 TESTS
// =============================================================================

func TestParseInt64(t *testing.T) {
	tests := []struct {
		name  string
		input interface{}
		want  int64
	}{
		{"float64", float64(42.0), 42},
		{"float64 with decimal", float64(3.14), 3},
		{"int64", int64(123), 123},
		{"int", int(456), 456},
		{"string integer", "789", 789},
		{"string negative", "-5", -5},
		{"string invalid", "abc", 0},
		{"nil", nil, 0},
		{"bool", true, 0},
		{"empty string", "", 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseInt64(tt.input)
			if got != tt.want {
				t.Errorf("parseInt64(%v) = %d, want %d", tt.input, got, tt.want)
			}
		})
	}
}

// =============================================================================
// MAP SAMPLER TESTS (ComfyUI)
// =============================================================================

func TestComfyUIProvider_MapSampler(t *testing.T) {
	p := NewComfyUIProvider("http://localhost:8188", nil)

	tests := []struct {
		input         string
		wantSampler   string
		wantScheduler string
	}{
		{"euler_a", "euler_ancestral", "normal"},
		{"euler_ancestral", "euler_ancestral", "normal"},
		{"euler", "euler", "normal"},
		{"dpm++_2m", "dpmpp_2m", "normal"},
		{"dpm++_2m_karras", "dpmpp_2m", "karras"},
		{"dpm++_sde", "dpmpp_sde", "normal"},
		{"dpm++_sde_karras", "dpmpp_sde", "karras"},
		{"ddim", "ddim", "normal"},
		{"uni_pc", "uni_pc", "normal"},
		{"lcm", "lcm", "normal"},
		{"unknown_sampler", "euler_ancestral", "normal"}, // default
		{"EULER_A", "euler_ancestral", "normal"},          // case insensitive
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			gotSampler, gotScheduler := p.mapSampler(tt.input)
			if gotSampler != tt.wantSampler {
				t.Errorf("mapSampler(%q) sampler = %q, want %q", tt.input, gotSampler, tt.wantSampler)
			}
			if gotScheduler != tt.wantScheduler {
				t.Errorf("mapSampler(%q) scheduler = %q, want %q", tt.input, gotScheduler, tt.wantScheduler)
			}
		})
	}
}

// =============================================================================
// COMFY URL TESTS
// =============================================================================

func TestComfyUIProvider_ComfyURL(t *testing.T) {
	p := NewComfyUIProvider("http://localhost:8188", nil)

	got := p.comfyURL("/system_stats")
	want := "http://localhost:8188/system_stats"
	if got != want {
		t.Errorf("comfyURL(/system_stats) = %q, want %q", got, want)
	}
}

func TestComfyUIProvider_ComfyURL_TrailingSlashStripped(t *testing.T) {
	p := NewComfyUIProvider("http://localhost:8188/", nil)

	got := p.comfyURL("/prompt")
	want := "http://localhost:8188/prompt"
	if got != want {
		t.Errorf("comfyURL(/prompt) = %q, want %q", got, want)
	}
}

// =============================================================================
// NEW COMFYUI PROVIDER TESTS
// =============================================================================

func TestNewComfyUIProvider(t *testing.T) {
	p := NewComfyUIProvider("http://localhost:8188/", nil)

	if p.baseURL != "http://localhost:8188" {
		t.Errorf("baseURL = %q, want trailing slash removed", p.baseURL)
	}
	if p.httpClient == nil {
		t.Error("httpClient should not be nil")
	}
	if p.clientID == "" {
		t.Error("clientID should be generated")
	}
	if !strings.HasPrefix(p.clientID, "rigrun_") {
		t.Errorf("clientID = %q, want prefix 'rigrun_'", p.clientID)
	}
}

func TestComfyUIProvider_Name(t *testing.T) {
	p := NewComfyUIProvider("http://localhost:8188", nil)
	if got := p.Name(); got != ProviderComfyUI {
		t.Errorf("Name() = %q, want %q", got, ProviderComfyUI)
	}
}

// =============================================================================
// BUILD TXT2IMG WORKFLOW TESTS
// =============================================================================

func TestComfyUIProvider_BuildTxt2ImgWorkflow(t *testing.T) {
	p := NewComfyUIProvider("http://localhost:8188", nil)

	req := GenerationRequest{
		Prompt:         "a beautiful sunset",
		NegativePrompt: "ugly, blurry",
		Width:          512,
		Height:         768,
		Steps:          20,
		CFGScale:       7.5,
		Seed:           42,
		Sampler:        "euler_a",
		BatchSize:      2,
		Model:          "sdxl_base.safetensors",
	}

	workflow := p.buildTxt2ImgWorkflow(req)

	// Verify the workflow has the expected nodes
	expectedNodes := []string{"1", "2", "3", "4", "5", "6", "7"}
	for _, nodeID := range expectedNodes {
		if _, ok := workflow[nodeID]; !ok {
			t.Errorf("workflow missing node %q", nodeID)
		}
	}

	// Verify checkpoint loader has the model
	node1, ok := workflow["1"].(map[string]interface{})
	if !ok {
		t.Fatal("node 1 is not a map")
	}
	inputs1, ok := node1["inputs"].(map[string]interface{})
	if !ok {
		t.Fatal("node 1 inputs is not a map")
	}
	if inputs1["ckpt_name"] != "sdxl_base.safetensors" {
		t.Errorf("node 1 ckpt_name = %v, want sdxl_base.safetensors", inputs1["ckpt_name"])
	}

	// Verify KSampler node has correct parameters
	node5, ok := workflow["5"].(map[string]interface{})
	if !ok {
		t.Fatal("node 5 is not a map")
	}
	inputs5, ok := node5["inputs"].(map[string]interface{})
	if !ok {
		t.Fatal("node 5 inputs is not a map")
	}
	if inputs5["steps"] != 20 {
		t.Errorf("KSampler steps = %v, want 20", inputs5["steps"])
	}
	if inputs5["cfg"] != 7.5 {
		t.Errorf("KSampler cfg = %v, want 7.5", inputs5["cfg"])
	}
	if inputs5["seed"] != int64(42) {
		t.Errorf("KSampler seed = %v, want 42", inputs5["seed"])
	}

	// Verify positive prompt
	node2, ok := workflow["2"].(map[string]interface{})
	if !ok {
		t.Fatal("node 2 is not a map")
	}
	inputs2, ok := node2["inputs"].(map[string]interface{})
	if !ok {
		t.Fatal("node 2 inputs is not a map")
	}
	if inputs2["text"] != "a beautiful sunset" {
		t.Errorf("positive prompt = %v, want 'a beautiful sunset'", inputs2["text"])
	}

	// Verify EmptyLatentImage dimensions
	node4, ok := workflow["4"].(map[string]interface{})
	if !ok {
		t.Fatal("node 4 is not a map")
	}
	inputs4, ok := node4["inputs"].(map[string]interface{})
	if !ok {
		t.Fatal("node 4 inputs is not a map")
	}
	if inputs4["width"] != 512 {
		t.Errorf("EmptyLatentImage width = %v, want 512", inputs4["width"])
	}
	if inputs4["height"] != 768 {
		t.Errorf("EmptyLatentImage height = %v, want 768", inputs4["height"])
	}
	if inputs4["batch_size"] != 2 {
		t.Errorf("EmptyLatentImage batch_size = %v, want 2", inputs4["batch_size"])
	}
}

func TestComfyUIProvider_BuildTxt2ImgWorkflow_DefaultModel(t *testing.T) {
	p := NewComfyUIProvider("http://localhost:8188", nil)

	req := GenerationRequest{
		Prompt: "test",
		Model:  "", // empty model should use default
	}

	workflow := p.buildTxt2ImgWorkflow(req)

	node1 := workflow["1"].(map[string]interface{})
	inputs := node1["inputs"].(map[string]interface{})
	if inputs["ckpt_name"] != "v1-5-pruned-emaonly.safetensors" {
		t.Errorf("default model = %v, want v1-5-pruned-emaonly.safetensors", inputs["ckpt_name"])
	}
}
