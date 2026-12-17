// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
// SPDX-License-Identifier: LicenseRef-Proprietary

package imagegen

// ============================================================================
// CONFIGURATION
// ============================================================================

// VRAMMode controls how VRAM is managed when coexisting with Ollama.
type VRAMMode string

const (
	// VRAMModeAuto checks Ollama loaded models and unloads if VRAM is tight.
	VRAMModeAuto VRAMMode = "auto"

	// VRAMModeAlwaysUnload always unloads Ollama models before generation.
	VRAMModeAlwaysUnload VRAMMode = "always_unload"

	// VRAMModeNeverUnload never touches Ollama models (risk of OOM).
	VRAMModeNeverUnload VRAMMode = "never_unload"
)

// Config holds all image generation configuration.
type Config struct {
	// ComfyUIURL is the ComfyUI server address.
	ComfyUIURL string `json:"comfyui_url" toml:"comfyui_url"`

	// SDWebUIURL is the Stable Diffusion WebUI (AUTOMATIC1111) server address.
	SDWebUIURL string `json:"sdwebui_url" toml:"sdwebui_url"`

	// DefaultProvider is which backend to use when none is specified.
	DefaultProvider ProviderType `json:"default_provider" toml:"default_provider"`

	// VRAMManagement controls VRAM coexistence with Ollama.
	VRAMManagement VRAMMode `json:"vram_management" toml:"vram_management"`

	// OllamaURL is the Ollama server address for VRAM management.
	OllamaURL string `json:"ollama_url" toml:"ollama_url"`

	// MaxBatchSize is the maximum images per generation request.
	MaxBatchSize int `json:"max_batch_size" toml:"max_batch_size"`

	// DefaultWidth is the default image width in pixels.
	DefaultWidth int `json:"default_width" toml:"default_width"`

	// DefaultHeight is the default image height in pixels.
	DefaultHeight int `json:"default_height" toml:"default_height"`

	// DefaultSteps is the default number of diffusion steps.
	DefaultSteps int `json:"default_steps" toml:"default_steps"`
}

// DefaultConfig returns a Config with production-ready defaults.
func DefaultConfig() Config {
	return Config{
		ComfyUIURL:      "http://127.0.0.1:8188",
		SDWebUIURL:      "http://127.0.0.1:7860",
		DefaultProvider: ProviderComfyUI,
		VRAMManagement:  VRAMModeAuto,
		OllamaURL:       "http://127.0.0.1:11434",
		MaxBatchSize:    4,
		DefaultWidth:    1024,
		DefaultHeight:   1024,
		DefaultSteps:    30,
	}
}

// ApplyDefaults fills in zero-value fields with defaults.
func (c *Config) ApplyDefaults() {
	defaults := DefaultConfig()
	if c.ComfyUIURL == "" {
		c.ComfyUIURL = defaults.ComfyUIURL
	}
	if c.SDWebUIURL == "" {
		c.SDWebUIURL = defaults.SDWebUIURL
	}
	if c.DefaultProvider == "" {
		c.DefaultProvider = defaults.DefaultProvider
	}
	if c.VRAMManagement == "" {
		c.VRAMManagement = defaults.VRAMManagement
	}
	if c.OllamaURL == "" {
		c.OllamaURL = defaults.OllamaURL
	}
	if c.MaxBatchSize <= 0 {
		c.MaxBatchSize = defaults.MaxBatchSize
	}
	if c.DefaultWidth <= 0 {
		c.DefaultWidth = defaults.DefaultWidth
	}
	if c.DefaultHeight <= 0 {
		c.DefaultHeight = defaults.DefaultHeight
	}
	if c.DefaultSteps <= 0 {
		c.DefaultSteps = defaults.DefaultSteps
	}
}
