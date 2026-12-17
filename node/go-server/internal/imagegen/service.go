// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
// SPDX-License-Identifier: LicenseRef-Proprietary

package imagegen

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
)

// ============================================================================
// SERVICE
// ============================================================================

// Service orchestrates image generation across multiple providers with
// VRAM management for coexistence with Ollama.
type Service struct {
	providers map[ProviderType]ImageGenProvider
	config    Config
	fileStore FileStorer
	mu        sync.RWMutex
}

// NewService creates a new image generation service from configuration.
// Initializes providers based on config and validates the FileStorer.
func NewService(cfg Config, fileStore FileStorer) *Service {
	cfg.ApplyDefaults()

	s := &Service{
		providers: make(map[ProviderType]ImageGenProvider),
		config:    cfg,
		fileStore: fileStore,
	}

	// Initialize ComfyUI provider
	if cfg.ComfyUIURL != "" {
		s.providers[ProviderComfyUI] = NewComfyUIProvider(cfg.ComfyUIURL, fileStore)
		log.Printf("IMAGEGEN_INIT | provider=comfyui url=%s", cfg.ComfyUIURL)
	}

	// Initialize SD WebUI provider
	if cfg.SDWebUIURL != "" {
		s.providers[ProviderSDWebUI] = NewSDWebUIProvider(cfg.SDWebUIURL, fileStore)
		log.Printf("IMAGEGEN_INIT | provider=sdwebui url=%s", cfg.SDWebUIURL)
	}

	return s
}

// Generate executes an image generation request, selecting the appropriate
// provider and managing VRAM before generation.
func (s *Service) Generate(ctx context.Context, req GenerationRequest, onProgress func(GenerationProgress)) (*GenerationResult, error) {
	s.mu.RLock()
	cfg := s.config
	s.mu.RUnlock()

	// Apply defaults to the request
	req.ApplyDefaults()

	// Override with config defaults where request uses zero values
	if req.Width == 1024 && cfg.DefaultWidth != 1024 && cfg.DefaultWidth > 0 {
		req.Width = cfg.DefaultWidth
	}
	if req.Height == 1024 && cfg.DefaultHeight != 1024 && cfg.DefaultHeight > 0 {
		req.Height = cfg.DefaultHeight
	}
	if req.Steps == 30 && cfg.DefaultSteps != 30 && cfg.DefaultSteps > 0 {
		req.Steps = cfg.DefaultSteps
	}

	// Validate
	if err := req.Validate(cfg.MaxBatchSize); err != nil {
		return nil, fmt.Errorf("invalid generation request: %w", err)
	}

	// Select provider
	provider, err := s.selectProvider(req.Provider)
	if err != nil {
		return nil, err
	}

	// VRAM management: unload Ollama models if needed
	if err := s.manageVRAM(ctx); err != nil {
		log.Printf("IMAGEGEN_VRAM_WARN | err=%v (continuing with generation)", err)
		// Non-fatal: continue with generation attempt
	}

	log.Printf("IMAGEGEN_START | provider=%s prompt=%q model=%s size=%dx%d steps=%d",
		provider.Name(), truncate(req.Prompt, 80), req.Model, req.Width, req.Height, req.Steps)

	// Execute generation
	result, err := provider.Generate(ctx, req, onProgress)
	if err != nil {
		return nil, fmt.Errorf("generation failed on %s: %w", provider.Name(), err)
	}

	log.Printf("IMAGEGEN_COMPLETE | provider=%s gen=%s images=%d duration=%s seed=%d",
		provider.Name(), result.ID, len(result.Images), result.Duration, result.Seed)

	return result, nil
}

// ListModels returns available models grouped by provider.
func (s *Service) ListModels(ctx context.Context) (map[ProviderType][]ModelInfo, error) {
	s.mu.RLock()
	providers := s.providers
	s.mu.RUnlock()

	result := make(map[ProviderType][]ModelInfo)
	var errs []string

	for name, provider := range providers {
		models, err := provider.ListModels(ctx)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		result[name] = models
	}

	if len(result) == 0 && len(errs) > 0 {
		return nil, fmt.Errorf("failed to list models from any provider: %s", strings.Join(errs, "; "))
	}

	return result, nil
}

// GetProviderStatus returns status information for all configured providers.
func (s *Service) GetProviderStatus(ctx context.Context) ([]ProviderStatus, error) {
	s.mu.RLock()
	providers := s.providers
	s.mu.RUnlock()

	statuses := make([]ProviderStatus, 0, len(providers))

	for _, provider := range providers {
		status, err := provider.GetStatus(ctx)
		if err != nil {
			statuses = append(statuses, ProviderStatus{
				Provider:  provider.Name(),
				Available: false,
			})
			continue
		}
		statuses = append(statuses, *status)
	}

	return statuses, nil
}

// SetModel switches the active model on the specified provider.
func (s *Service) SetModel(ctx context.Context, providerType ProviderType, modelName string) error {
	provider, err := s.selectProvider(providerType)
	if err != nil {
		return err
	}
	return provider.SetModel(ctx, modelName)
}

// GetConfig returns a copy of the current configuration.
func (s *Service) GetConfig() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.config
}

// UpdateConfig updates the service configuration. Providers are re-initialized
// if their URLs change.
func (s *Service) UpdateConfig(cfg Config) {
	s.mu.Lock()
	defer s.mu.Unlock()

	oldCfg := s.config
	cfg.ApplyDefaults()
	s.config = cfg

	// Re-initialize providers if URLs changed
	if cfg.ComfyUIURL != oldCfg.ComfyUIURL {
		if cfg.ComfyUIURL != "" {
			s.providers[ProviderComfyUI] = NewComfyUIProvider(cfg.ComfyUIURL, s.fileStore)
			log.Printf("IMAGEGEN_RECONFIG | provider=comfyui url=%s", cfg.ComfyUIURL)
		} else {
			delete(s.providers, ProviderComfyUI)
		}
	}

	if cfg.SDWebUIURL != oldCfg.SDWebUIURL {
		if cfg.SDWebUIURL != "" {
			s.providers[ProviderSDWebUI] = NewSDWebUIProvider(cfg.SDWebUIURL, s.fileStore)
			log.Printf("IMAGEGEN_RECONFIG | provider=sdwebui url=%s", cfg.SDWebUIURL)
		} else {
			delete(s.providers, ProviderSDWebUI)
		}
	}
}

// EnhancePrompt uses a local LLM (via Ollama) to improve an image generation prompt.
// The LLM rewrites the prompt to be more detailed and effective for Stable Diffusion.
func (s *Service) EnhancePrompt(ctx context.Context, prompt string, ollamaURL string) (string, error) {
	if ollamaURL == "" {
		s.mu.RLock()
		ollamaURL = s.config.OllamaURL
		s.mu.RUnlock()
	}

	if ollamaURL == "" {
		return prompt, fmt.Errorf("ollama URL not configured for prompt enhancement")
	}

	systemPrompt := `You are an expert at writing prompts for Stable Diffusion image generation.
Given a user's description, rewrite it into an optimized Stable Diffusion prompt.
Include relevant style tags, quality boosters, and descriptive details.
Output ONLY the enhanced prompt text, nothing else.
Do not include any explanations, labels, or markdown formatting.`

	reqBody := map[string]interface{}{
		"model": "qwen3:4b", // Use a small, fast model for prompt enhancement
		"messages": []map[string]string{
			{"role": "system", "content": systemPrompt},
			{"role": "user", "content": "Enhance this image prompt: " + prompt},
		},
		"stream": false,
		"options": map[string]interface{}{
			"temperature": 0.7,
			"num_predict": 500,
		},
	}

	body, err := json.Marshal(reqBody)
	if err != nil {
		return prompt, fmt.Errorf("failed to marshal enhance request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(ollamaURL, "/")+"/api/chat", bytes.NewReader(body))
	if err != nil {
		return prompt, fmt.Errorf("failed to create enhance request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(httpReq)
	if err != nil {
		return prompt, fmt.Errorf("ollama enhance request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return prompt, fmt.Errorf("ollama returned %d: %s", resp.StatusCode, string(respBody))
	}

	var ollamaResp struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&ollamaResp); err != nil {
		return prompt, fmt.Errorf("failed to decode ollama response: %w", err)
	}

	enhanced := strings.TrimSpace(ollamaResp.Message.Content)
	if enhanced == "" {
		return prompt, nil // Fall back to original if LLM returns empty
	}

	log.Printf("IMAGEGEN_ENHANCE | original=%q enhanced=%q", truncate(prompt, 60), truncate(enhanced, 60))
	return enhanced, nil
}

// ============================================================================
// PROVIDER SELECTION
// ============================================================================

// selectProvider returns the provider for the given type, falling back to default.
func (s *Service) selectProvider(requested ProviderType) (ImageGenProvider, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	// Use requested provider if specified
	if requested != "" {
		provider, ok := s.providers[requested]
		if !ok {
			return nil, fmt.Errorf("provider %s is not configured", requested)
		}
		return provider, nil
	}

	// Use default provider
	provider, ok := s.providers[s.config.DefaultProvider]
	if ok {
		return provider, nil
	}

	// Fall back to any available provider
	for _, provider := range s.providers {
		return provider, nil
	}

	return nil, fmt.Errorf("no image generation providers configured")
}

// ============================================================================
// VRAM MANAGEMENT
// ============================================================================

// manageVRAM checks Ollama's loaded models and optionally unloads them to free
// GPU VRAM for image generation. This prevents OOM errors when both Ollama and
// image generation backends share the same GPU.
func (s *Service) manageVRAM(ctx context.Context) error {
	s.mu.RLock()
	mode := s.config.VRAMManagement
	ollamaURL := s.config.OllamaURL
	s.mu.RUnlock()

	if mode == VRAMModeNeverUnload {
		return nil
	}

	if ollamaURL == "" {
		return nil
	}

	// Check what models Ollama has loaded
	runningModels, err := s.getOllamaRunningModels(ctx, ollamaURL)
	if err != nil {
		return fmt.Errorf("failed to check Ollama running models: %w", err)
	}

	if len(runningModels) == 0 {
		return nil // No models loaded, VRAM is free
	}

	if mode == VRAMModeAuto {
		// In auto mode, only unload if there are models consuming VRAM
		log.Printf("IMAGEGEN_VRAM | auto mode: %d Ollama models loaded, unloading for image generation", len(runningModels))
	}

	// Unload all loaded models by sending a generate request with keep_alive=0
	for _, model := range runningModels {
		if err := s.unloadOllamaModel(ctx, ollamaURL, model); err != nil {
			log.Printf("IMAGEGEN_VRAM_WARN | failed to unload model %s: %v", model, err)
		} else {
			log.Printf("IMAGEGEN_VRAM | unloaded model %s", model)
		}
	}

	// Give the GPU a moment to release VRAM
	time.Sleep(500 * time.Millisecond)

	return nil
}

// ollamaRunningModel represents a model in Ollama's ps output.
type ollamaRunningModel struct {
	Name  string `json:"name"`
	Model string `json:"model"`
}

// getOllamaRunningModels queries Ollama's /api/ps endpoint for loaded models.
func (s *Service) getOllamaRunningModels(ctx context.Context, ollamaURL string) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		strings.TrimRight(ollamaURL, "/")+"/api/ps", nil)
	if err != nil {
		return nil, err
	}

	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ollama /api/ps returned %d", resp.StatusCode)
	}

	var result struct {
		Models []ollamaRunningModel `json:"models"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, err
	}

	names := make([]string, 0, len(result.Models))
	for _, m := range result.Models {
		name := m.Name
		if name == "" {
			name = m.Model
		}
		if name != "" {
			names = append(names, name)
		}
	}

	return names, nil
}

// unloadOllamaModel unloads a model from Ollama VRAM by sending a generate
// request with keep_alive=0.
func (s *Service) unloadOllamaModel(ctx context.Context, ollamaURL, modelName string) error {
	reqBody := map[string]interface{}{
		"model":      modelName,
		"keep_alive": 0,
	}

	body, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(ollamaURL, "/")+"/api/generate", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	// Drain response body
	io.Copy(io.Discard, resp.Body)

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("ollama unload returned %d", resp.StatusCode)
	}

	return nil
}
