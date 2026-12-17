// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
// SPDX-License-Identifier: LicenseRef-Proprietary

package imagegen

import (
	"strings"
	"testing"
)

// =============================================================================
// PROVIDER TYPE TESTS
// =============================================================================

func TestProviderType_Valid(t *testing.T) {
	tests := []struct {
		name     string
		provider ProviderType
		want     bool
	}{
		{"comfyui is valid", ProviderComfyUI, true},
		{"sdwebui is valid", ProviderSDWebUI, true},
		{"empty is invalid", ProviderType(""), false},
		{"unknown is invalid", ProviderType("dalle"), false},
		{"case sensitive", ProviderType("ComfyUI"), false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.provider.Valid()
			if got != tt.want {
				t.Errorf("ProviderType(%q).Valid() = %v, want %v", tt.provider, got, tt.want)
			}
		})
	}
}

func TestProviderType_String(t *testing.T) {
	if got := ProviderComfyUI.String(); got != "comfyui" {
		t.Errorf("ProviderComfyUI.String() = %q, want %q", got, "comfyui")
	}
	if got := ProviderSDWebUI.String(); got != "sdwebui" {
		t.Errorf("ProviderSDWebUI.String() = %q, want %q", got, "sdwebui")
	}
}

// =============================================================================
// DEFAULT GENERATION REQUEST TESTS
// =============================================================================

func TestDefaultGenerationRequest(t *testing.T) {
	d := DefaultGenerationRequest()

	if d.Width != 1024 {
		t.Errorf("Width = %d, want 1024", d.Width)
	}
	if d.Height != 1024 {
		t.Errorf("Height = %d, want 1024", d.Height)
	}
	if d.Steps != 30 {
		t.Errorf("Steps = %d, want 30", d.Steps)
	}
	if d.CFGScale != 7.0 {
		t.Errorf("CFGScale = %f, want 7.0", d.CFGScale)
	}
	if d.Seed != -1 {
		t.Errorf("Seed = %d, want -1", d.Seed)
	}
	if d.Sampler != "euler_a" {
		t.Errorf("Sampler = %q, want %q", d.Sampler, "euler_a")
	}
	if d.BatchSize != 1 {
		t.Errorf("BatchSize = %d, want 1", d.BatchSize)
	}
}

// =============================================================================
// APPLY DEFAULTS TESTS
// =============================================================================

func TestGenerationRequest_ApplyDefaults(t *testing.T) {
	tests := []struct {
		name      string
		req       GenerationRequest
		checkFunc func(t *testing.T, r GenerationRequest)
	}{
		{
			name: "fills zero-value width and height",
			req:  GenerationRequest{},
			checkFunc: func(t *testing.T, r GenerationRequest) {
				if r.Width != 1024 {
					t.Errorf("Width = %d, want 1024", r.Width)
				}
				if r.Height != 1024 {
					t.Errorf("Height = %d, want 1024", r.Height)
				}
			},
		},
		{
			name: "preserves non-zero width",
			req:  GenerationRequest{Width: 512},
			checkFunc: func(t *testing.T, r GenerationRequest) {
				if r.Width != 512 {
					t.Errorf("Width = %d, want 512 (should be preserved)", r.Width)
				}
			},
		},
		{
			name: "fills zero-value steps",
			req:  GenerationRequest{},
			checkFunc: func(t *testing.T, r GenerationRequest) {
				if r.Steps != 30 {
					t.Errorf("Steps = %d, want 30", r.Steps)
				}
			},
		},
		{
			name: "fills zero-value CFGScale",
			req:  GenerationRequest{},
			checkFunc: func(t *testing.T, r GenerationRequest) {
				if r.CFGScale != 7.0 {
					t.Errorf("CFGScale = %f, want 7.0", r.CFGScale)
				}
			},
		},
		{
			name: "fills empty sampler",
			req:  GenerationRequest{},
			checkFunc: func(t *testing.T, r GenerationRequest) {
				if r.Sampler != "euler_a" {
					t.Errorf("Sampler = %q, want %q", r.Sampler, "euler_a")
				}
			},
		},
		{
			name: "preserves non-empty sampler",
			req:  GenerationRequest{Sampler: "ddim"},
			checkFunc: func(t *testing.T, r GenerationRequest) {
				if r.Sampler != "ddim" {
					t.Errorf("Sampler = %q, want %q (should be preserved)", r.Sampler, "ddim")
				}
			},
		},
		{
			name: "fills zero-value batch size",
			req:  GenerationRequest{},
			checkFunc: func(t *testing.T, r GenerationRequest) {
				if r.BatchSize != 1 {
					t.Errorf("BatchSize = %d, want 1", r.BatchSize)
				}
			},
		},
		{
			name: "negative width gets default",
			req:  GenerationRequest{Width: -1},
			checkFunc: func(t *testing.T, r GenerationRequest) {
				if r.Width != 1024 {
					t.Errorf("Width = %d, want 1024 (negative should get default)", r.Width)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.req.ApplyDefaults()
			tt.checkFunc(t, tt.req)
		})
	}
}

// =============================================================================
// VALIDATE TESTS
// =============================================================================

func TestGenerationRequest_Validate(t *testing.T) {
	// Helper to create a valid request as baseline.
	validReq := func() GenerationRequest {
		r := DefaultGenerationRequest()
		r.Prompt = "a beautiful landscape"
		return r
	}

	tests := []struct {
		name         string
		req          GenerationRequest
		maxBatchSize int
		wantErr      bool
		errContains  string
	}{
		{
			name:         "valid request",
			req:          validReq(),
			maxBatchSize: 4,
			wantErr:      false,
		},
		{
			name: "empty prompt",
			req: func() GenerationRequest {
				r := validReq()
				r.Prompt = ""
				return r
			}(),
			maxBatchSize: 4,
			wantErr:      true,
			errContains:  "prompt is required",
		},
		{
			name: "prompt too long",
			req: func() GenerationRequest {
				r := validReq()
				r.Prompt = strings.Repeat("a", 10001)
				return r
			}(),
			maxBatchSize: 4,
			wantErr:      true,
			errContains:  "maximum length",
		},
		{
			name: "width too small",
			req: func() GenerationRequest {
				r := validReq()
				r.Width = 32
				return r
			}(),
			maxBatchSize: 4,
			wantErr:      true,
			errContains:  "width must be between",
		},
		{
			name: "width too large",
			req: func() GenerationRequest {
				r := validReq()
				r.Width = 8192
				return r
			}(),
			maxBatchSize: 4,
			wantErr:      true,
			errContains:  "width must be between",
		},
		{
			name: "height too small",
			req: func() GenerationRequest {
				r := validReq()
				r.Height = 16
				return r
			}(),
			maxBatchSize: 4,
			wantErr:      true,
			errContains:  "height must be between",
		},
		{
			name: "height too large",
			req: func() GenerationRequest {
				r := validReq()
				r.Height = 5000
				return r
			}(),
			maxBatchSize: 4,
			wantErr:      true,
			errContains:  "height must be between",
		},
		{
			name: "width not multiple of 8",
			req: func() GenerationRequest {
				r := validReq()
				r.Width = 1023
				return r
			}(),
			maxBatchSize: 4,
			wantErr:      true,
			errContains:  "multiple of 8",
		},
		{
			name: "height not multiple of 8",
			req: func() GenerationRequest {
				r := validReq()
				r.Height = 513
				return r
			}(),
			maxBatchSize: 4,
			wantErr:      true,
			errContains:  "multiple of 8",
		},
		{
			name: "steps too low",
			req: func() GenerationRequest {
				r := validReq()
				r.Steps = 0
				return r
			}(),
			maxBatchSize: 4,
			wantErr:      true,
			errContains:  "steps must be between",
		},
		{
			name: "steps too high",
			req: func() GenerationRequest {
				r := validReq()
				r.Steps = 200
				return r
			}(),
			maxBatchSize: 4,
			wantErr:      true,
			errContains:  "steps must be between",
		},
		{
			name: "cfg_scale too low",
			req: func() GenerationRequest {
				r := validReq()
				r.CFGScale = 0.5
				return r
			}(),
			maxBatchSize: 4,
			wantErr:      true,
			errContains:  "cfg_scale must be between",
		},
		{
			name: "cfg_scale too high",
			req: func() GenerationRequest {
				r := validReq()
				r.CFGScale = 50.0
				return r
			}(),
			maxBatchSize: 4,
			wantErr:      true,
			errContains:  "cfg_scale must be between",
		},
		{
			name: "batch_size too high",
			req: func() GenerationRequest {
				r := validReq()
				r.BatchSize = 5
				return r
			}(),
			maxBatchSize: 4,
			wantErr:      true,
			errContains:  "batch_size must be between",
		},
		{
			name: "denoising_strength negative",
			req: func() GenerationRequest {
				r := validReq()
				r.DenoisingStrength = -0.1
				return r
			}(),
			maxBatchSize: 4,
			wantErr:      true,
			errContains:  "denoising_strength must be between",
		},
		{
			name: "denoising_strength too high",
			req: func() GenerationRequest {
				r := validReq()
				r.DenoisingStrength = 1.5
				return r
			}(),
			maxBatchSize: 4,
			wantErr:      true,
			errContains:  "denoising_strength must be between",
		},
		{
			name: "invalid provider",
			req: func() GenerationRequest {
				r := validReq()
				r.Provider = ProviderType("invalid_provider")
				return r
			}(),
			maxBatchSize: 4,
			wantErr:      true,
			errContains:  "invalid provider",
		},
		{
			name: "valid provider comfyui",
			req: func() GenerationRequest {
				r := validReq()
				r.Provider = ProviderComfyUI
				return r
			}(),
			maxBatchSize: 4,
			wantErr:      false,
		},
		{
			name: "valid provider sdwebui",
			req: func() GenerationRequest {
				r := validReq()
				r.Provider = ProviderSDWebUI
				return r
			}(),
			maxBatchSize: 4,
			wantErr:      false,
		},
		{
			name: "empty provider is valid",
			req: func() GenerationRequest {
				r := validReq()
				r.Provider = ""
				return r
			}(),
			maxBatchSize: 4,
			wantErr:      false,
		},
		{
			name: "valid denoising_strength at boundary 0.0",
			req: func() GenerationRequest {
				r := validReq()
				r.DenoisingStrength = 0.0
				return r
			}(),
			maxBatchSize: 4,
			wantErr:      false,
		},
		{
			name: "valid denoising_strength at boundary 1.0",
			req: func() GenerationRequest {
				r := validReq()
				r.DenoisingStrength = 1.0
				return r
			}(),
			maxBatchSize: 4,
			wantErr:      false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.req.Validate(tt.maxBatchSize)
			if tt.wantErr && err == nil {
				t.Error("Validate() returned nil, want error")
			}
			if !tt.wantErr && err != nil {
				t.Errorf("Validate() returned error: %v", err)
			}
			if tt.wantErr && err != nil && tt.errContains != "" {
				if !strings.Contains(err.Error(), tt.errContains) {
					t.Errorf("Validate() error = %q, want it to contain %q", err.Error(), tt.errContains)
				}
			}
		})
	}
}

// =============================================================================
// IS IMG2IMG TESTS
// =============================================================================

func TestGenerationRequest_IsImg2Img(t *testing.T) {
	tests := []struct {
		name            string
		sourceImagePath string
		want            bool
	}{
		{"empty path is not img2img", "", false},
		{"with path is img2img", "/tmp/source.png", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := GenerationRequest{SourceImagePath: tt.sourceImagePath}
			if got := r.IsImg2Img(); got != tt.want {
				t.Errorf("IsImg2Img() = %v, want %v", got, tt.want)
			}
		})
	}
}

// =============================================================================
// GENERATE ID TESTS
// =============================================================================

func TestGenerateID(t *testing.T) {
	id1 := generateID("test_")
	id2 := generateID("test_")

	if !strings.HasPrefix(id1, "test_") {
		t.Errorf("generateID(\"test_\") = %q, want prefix \"test_\"", id1)
	}

	if id1 == id2 {
		t.Error("generateID should produce unique IDs")
	}

	// Should be prefix + 24 hex chars (12 random bytes)
	suffix := strings.TrimPrefix(id1, "test_")
	if len(suffix) != 24 {
		t.Errorf("generateID suffix length = %d, want 24 hex chars", len(suffix))
	}
}
