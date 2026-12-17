// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
// SPDX-License-Identifier: LicenseRef-Proprietary

package imagegen

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

// ============================================================================
// SD WEBUI PROVIDER (AUTOMATIC1111)
// ============================================================================

// SDWebUIProvider implements ImageGenProvider for the AUTOMATIC1111 Stable Diffusion WebUI API.
type SDWebUIProvider struct {
	baseURL    string
	httpClient *http.Client
	fileStore  FileStorer
}

// NewSDWebUIProvider creates a Stable Diffusion WebUI provider targeting the given base URL.
func NewSDWebUIProvider(baseURL string, fileStore FileStorer) *SDWebUIProvider {
	return &SDWebUIProvider{
		baseURL: strings.TrimRight(baseURL, "/"),
		httpClient: &http.Client{
			Timeout: 5 * time.Minute,
		},
		fileStore: fileStore,
	}
}

// Name returns ProviderSDWebUI.
func (p *SDWebUIProvider) Name() ProviderType {
	return ProviderSDWebUI
}

// IsAvailable checks if SD WebUI is reachable via GET /sdapi/v1/sd-models.
func (p *SDWebUIProvider) IsAvailable(ctx context.Context) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL+"/sdapi/v1/sd-models", nil)
	if err != nil {
		return false
	}
	resp, err := p.httpClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// Generate executes txt2img or img2img via the SD WebUI API with progress polling.
func (p *SDWebUIProvider) Generate(ctx context.Context, req GenerationRequest, onProgress func(GenerationProgress)) (*GenerationResult, error) {
	startTime := time.Now()
	genID := generateID("gen_")

	log.Printf("IMAGEGEN_SDWEBUI | gen=%s prompt=%q steps=%d size=%dx%d",
		genID, truncate(req.Prompt, 80), req.Steps, req.Width, req.Height)

	var images []GeneratedImage
	var usedSeed int64
	var err error

	if req.IsImg2Img() {
		images, usedSeed, err = p.generateImg2Img(ctx, req, genID, onProgress)
	} else {
		images, usedSeed, err = p.generateTxt2Img(ctx, req, genID, onProgress)
	}
	if err != nil {
		return nil, err
	}

	return &GenerationResult{
		ID:       genID,
		Images:   images,
		Seed:     usedSeed,
		Model:    req.Model,
		Duration: time.Since(startTime),
		Provider: ProviderSDWebUI,
	}, nil
}

// ListModels returns available SD models via GET /sdapi/v1/sd-models.
func (p *SDWebUIProvider) ListModels(ctx context.Context) ([]ModelInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL+"/sdapi/v1/sd-models", nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := p.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to query SD WebUI models: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return nil, fmt.Errorf("SD WebUI sd-models returned %d: %s", resp.StatusCode, string(body))
	}

	var sdModels []struct {
		Title    string `json:"title"`
		Filename string `json:"filename"`
		Hash     string `json:"hash"`
		ModelName string `json:"model_name"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&sdModels); err != nil {
		return nil, fmt.Errorf("failed to decode sd-models: %w", err)
	}

	models := make([]ModelInfo, 0, len(sdModels))
	for _, m := range sdModels {
		models = append(models, ModelInfo{
			Name:     m.Title,
			Filename: m.Filename,
			Hash:     m.Hash,
			Type:     "checkpoint",
		})
	}

	return models, nil
}

// GetStatus returns the SD WebUI status including current model via GET /sdapi/v1/options.
func (p *SDWebUIProvider) GetStatus(ctx context.Context) (*ProviderStatus, error) {
	status := &ProviderStatus{
		Provider: ProviderSDWebUI,
		URL:      p.baseURL,
	}

	// Check availability
	if !p.IsAvailable(ctx) {
		status.Available = false
		return status, nil
	}
	status.Available = true

	// Get current options for active model
	optReq, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL+"/sdapi/v1/options", nil)
	if err != nil {
		return status, nil
	}

	optResp, err := p.httpClient.Do(optReq)
	if err != nil {
		return status, nil
	}
	defer optResp.Body.Close()

	if optResp.StatusCode == http.StatusOK {
		var options struct {
			SDModelCheckpoint string `json:"sd_model_checkpoint"`
		}
		if err := json.NewDecoder(optResp.Body).Decode(&options); err == nil {
			status.CurrentModel = options.SDModelCheckpoint
		}
	}

	// Get available models
	models, err := p.ListModels(ctx)
	if err == nil {
		status.Models = models
	}

	// Get GPU info via cmd-flags or memory endpoint
	p.fetchGPUInfo(ctx, status)

	return status, nil
}

// SetModel switches the active checkpoint via POST /sdapi/v1/options.
func (p *SDWebUIProvider) SetModel(ctx context.Context, modelName string) error {
	payload := map[string]interface{}{
		"sd_model_checkpoint": modelName,
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to marshal options: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/sdapi/v1/options", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := p.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("failed to set model: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("SD WebUI options returned %d: %s", resp.StatusCode, string(respBody))
	}

	log.Printf("IMAGEGEN_SDWEBUI | model_changed=%s", modelName)
	return nil
}

// ============================================================================
// TXT2IMG
// ============================================================================

// sdTxt2ImgRequest is the request body for POST /sdapi/v1/txt2img.
type sdTxt2ImgRequest struct {
	Prompt            string  `json:"prompt"`
	NegativePrompt    string  `json:"negative_prompt"`
	Width             int     `json:"width"`
	Height            int     `json:"height"`
	Steps             int     `json:"steps"`
	CFGScale          float64 `json:"cfg_scale"`
	Seed              int64   `json:"seed"`
	SamplerName       string  `json:"sampler_name"`
	BatchSize         int     `json:"batch_size"`
	NIter             int     `json:"n_iter"`
	SaveImages        bool    `json:"save_images"`
	SendImages        bool    `json:"send_images"`
}

// sdGenerationResponse is the response from txt2img and img2img endpoints.
type sdGenerationResponse struct {
	Images     []string               `json:"images"` // base64-encoded PNG
	Parameters map[string]interface{} `json:"parameters"`
	Info       string                 `json:"info"` // JSON string with generation info
}

// sdGenerationInfo is parsed from the "info" field of sdGenerationResponse.
type sdGenerationInfo struct {
	Seed     int64  `json:"seed"`
	AllSeeds []int64 `json:"all_seeds"`
}

// generateTxt2Img performs text-to-image generation via POST /sdapi/v1/txt2img.
func (p *SDWebUIProvider) generateTxt2Img(ctx context.Context, req GenerationRequest, genID string, onProgress func(GenerationProgress)) ([]GeneratedImage, int64, error) {
	sdReq := sdTxt2ImgRequest{
		Prompt:         req.Prompt,
		NegativePrompt: req.NegativePrompt,
		Width:          req.Width,
		Height:         req.Height,
		Steps:          req.Steps,
		CFGScale:       req.CFGScale,
		Seed:           req.Seed,
		SamplerName:    p.mapSampler(req.Sampler),
		BatchSize:      req.BatchSize,
		NIter:          1,
		SaveImages:     false,
		SendImages:     true,
	}

	body, err := json.Marshal(sdReq)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to marshal txt2img request: %w", err)
	}

	// Start progress polling in background
	progressCtx, progressCancel := context.WithCancel(ctx)
	defer progressCancel()

	if onProgress != nil {
		go p.pollProgressLoop(progressCtx, req.Steps, onProgress)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/sdapi/v1/txt2img", bytes.NewReader(body))
	if err != nil {
		return nil, 0, fmt.Errorf("failed to create txt2img request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := p.httpClient.Do(httpReq)
	if err != nil {
		return nil, 0, fmt.Errorf("txt2img request failed: %w", err)
	}
	defer resp.Body.Close()

	// Stop progress polling
	progressCancel()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return nil, 0, fmt.Errorf("SD WebUI txt2img returned %d: %s", resp.StatusCode, string(respBody))
	}

	var sdResp sdGenerationResponse
	if err := json.NewDecoder(resp.Body).Decode(&sdResp); err != nil {
		return nil, 0, fmt.Errorf("failed to decode txt2img response: %w", err)
	}

	return p.processSDResponse(sdResp, genID, req.Width, req.Height)
}

// ============================================================================
// IMG2IMG
// ============================================================================

// sdImg2ImgRequest is the request body for POST /sdapi/v1/img2img.
type sdImg2ImgRequest struct {
	Prompt            string   `json:"prompt"`
	NegativePrompt    string   `json:"negative_prompt"`
	InitImages        []string `json:"init_images"` // base64-encoded
	Width             int      `json:"width"`
	Height            int      `json:"height"`
	Steps             int      `json:"steps"`
	CFGScale          float64  `json:"cfg_scale"`
	Seed              int64    `json:"seed"`
	SamplerName       string   `json:"sampler_name"`
	DenoisingStrength float64  `json:"denoising_strength"`
	BatchSize         int      `json:"batch_size"`
	NIter             int      `json:"n_iter"`
	SaveImages        bool     `json:"save_images"`
	SendImages        bool     `json:"send_images"`
}

// generateImg2Img performs image-to-image generation via POST /sdapi/v1/img2img.
func (p *SDWebUIProvider) generateImg2Img(ctx context.Context, req GenerationRequest, genID string, onProgress func(GenerationProgress)) ([]GeneratedImage, int64, error) {
	// Read the source image from disk and base64-encode it
	imgFile, err := readFileAsBase64(req.SourceImagePath)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to read source image %s: %w", req.SourceImagePath, err)
	}

	denoise := req.DenoisingStrength
	if denoise <= 0 {
		denoise = 0.75 // default denoising strength for img2img
	}

	sdReq := sdImg2ImgRequest{
		Prompt:            req.Prompt,
		NegativePrompt:    req.NegativePrompt,
		InitImages:        []string{imgFile},
		Width:             req.Width,
		Height:            req.Height,
		Steps:             req.Steps,
		CFGScale:          req.CFGScale,
		Seed:              req.Seed,
		SamplerName:       p.mapSampler(req.Sampler),
		DenoisingStrength: denoise,
		BatchSize:         req.BatchSize,
		NIter:             1,
		SaveImages:        false,
		SendImages:        true,
	}

	body, err := json.Marshal(sdReq)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to marshal img2img request: %w", err)
	}

	// Start progress polling
	progressCtx, progressCancel := context.WithCancel(ctx)
	defer progressCancel()

	if onProgress != nil {
		go p.pollProgressLoop(progressCtx, req.Steps, onProgress)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/sdapi/v1/img2img", bytes.NewReader(body))
	if err != nil {
		return nil, 0, fmt.Errorf("failed to create img2img request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := p.httpClient.Do(httpReq)
	if err != nil {
		return nil, 0, fmt.Errorf("img2img request failed: %w", err)
	}
	defer resp.Body.Close()

	progressCancel()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return nil, 0, fmt.Errorf("SD WebUI img2img returned %d: %s", resp.StatusCode, string(respBody))
	}

	var sdResp sdGenerationResponse
	if err := json.NewDecoder(resp.Body).Decode(&sdResp); err != nil {
		return nil, 0, fmt.Errorf("failed to decode img2img response: %w", err)
	}

	return p.processSDResponse(sdResp, genID, req.Width, req.Height)
}

// ============================================================================
// PROGRESS POLLING
// ============================================================================

// pollProgressLoop polls GET /sdapi/v1/progress until the context is cancelled.
func (p *SDWebUIProvider) pollProgressLoop(ctx context.Context, totalSteps int, onProgress func(GenerationProgress)) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			p.fetchProgress(ctx, totalSteps, onProgress)
		}
	}
}

// fetchProgress queries GET /sdapi/v1/progress for the current generation status.
func (p *SDWebUIProvider) fetchProgress(ctx context.Context, totalSteps int, onProgress func(GenerationProgress)) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL+"/sdapi/v1/progress", nil)
	if err != nil {
		return
	}

	resp, err := p.httpClient.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return
	}

	var progress struct {
		Progress    float64 `json:"progress"`
		ETA         float64 `json:"eta_relative"`
		State       struct {
			Skipped      bool   `json:"skipped"`
			Interrupted  bool   `json:"interrupted"`
			Job          string `json:"job"`
			JobCount     int    `json:"job_count"`
			JobTimestamp string `json:"job_timestamp"`
			JobNo        int    `json:"job_no"`
			SamplingStep int    `json:"sampling_step"`
			SamplingSteps int   `json:"sampling_steps"`
		} `json:"state"`
		CurrentImage string `json:"current_image"` // base64 preview
	}

	if err := json.NewDecoder(resp.Body).Decode(&progress); err != nil {
		return
	}

	step := progress.State.SamplingStep
	steps := progress.State.SamplingSteps
	if steps <= 0 {
		steps = totalSteps
	}

	gp := GenerationProgress{
		Step:       step,
		TotalSteps: steps,
		Progress:   progress.Progress,
	}

	onProgress(gp)
}

// ============================================================================
// RESPONSE PROCESSING
// ============================================================================

// processSDResponse decodes base64 images from SD WebUI and saves them via FileStorer.
func (p *SDWebUIProvider) processSDResponse(sdResp sdGenerationResponse, genID string, width, height int) ([]GeneratedImage, int64, error) {
	if len(sdResp.Images) == 0 {
		return nil, 0, fmt.Errorf("SD WebUI returned no images")
	}

	// Parse generation info for seed
	var usedSeed int64 = -1
	if sdResp.Info != "" {
		var info sdGenerationInfo
		if err := json.Unmarshal([]byte(sdResp.Info), &info); err == nil {
			usedSeed = info.Seed
		}
	}

	images := make([]GeneratedImage, 0, len(sdResp.Images))
	for i, b64Image := range sdResp.Images {
		// SD WebUI returns pure base64 (no data URI prefix)
		imageData, err := base64.StdEncoding.DecodeString(b64Image)
		if err != nil {
			log.Printf("IMAGEGEN_SDWEBUI | gen=%s image=%d decode_error=%v", genID, i, err)
			continue
		}

		storageName := fmt.Sprintf("%s_%d.png", genID, i)
		fileID, filePath, err := p.fileStore.SaveFile(storageName, imageData, "image/png")
		if err != nil {
			return nil, 0, fmt.Errorf("failed to save image %d: %w", i, err)
		}

		images = append(images, GeneratedImage{
			FileID:   fileID,
			FilePath: filePath,
			Width:    width,
			Height:   height,
			Index:    i,
		})
	}

	if len(images) == 0 {
		return nil, 0, fmt.Errorf("failed to process any images from SD WebUI response")
	}

	return images, usedSeed, nil
}

// ============================================================================
// HELPERS
// ============================================================================

// mapSampler converts generic sampler names to SD WebUI sampler names.
func (p *SDWebUIProvider) mapSampler(sampler string) string {
	switch strings.ToLower(sampler) {
	case "euler_a", "euler_ancestral":
		return "Euler a"
	case "euler":
		return "Euler"
	case "dpm++_2m":
		return "DPM++ 2M"
	case "dpm++_2m_karras":
		return "DPM++ 2M Karras"
	case "dpm++_sde":
		return "DPM++ SDE"
	case "dpm++_sde_karras":
		return "DPM++ SDE Karras"
	case "ddim":
		return "DDIM"
	case "uni_pc":
		return "UniPC"
	case "lcm":
		return "LCM"
	default:
		return "Euler a"
	}
}

// fetchGPUInfo tries to retrieve GPU information from SD WebUI.
func (p *SDWebUIProvider) fetchGPUInfo(ctx context.Context, status *ProviderStatus) {
	// SD WebUI exposes GPU info via /sdapi/v1/memory
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL+"/sdapi/v1/memory", nil)
	if err != nil {
		return
	}

	resp, err := p.httpClient.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return
	}

	var memInfo struct {
		RAM struct {
			Free  int64 `json:"free"`
			Used  int64 `json:"used"`
			Total int64 `json:"total"`
		} `json:"ram"`
		CUDA map[string]struct {
			Free  int64 `json:"free"`
			Used  int64 `json:"used"`
			Total int64 `json:"total"`
		} `json:"cuda"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&memInfo); err != nil {
		return
	}

	for name, gpu := range memInfo.CUDA {
		totalGB := float64(gpu.Total) / (1024 * 1024 * 1024)
		freeGB := float64(gpu.Free) / (1024 * 1024 * 1024)
		status.GPUInfo = fmt.Sprintf("%s (%.1f GB total, %.1f GB free)", name, totalGB, freeGB)
		break // only report first GPU
	}
}

// readFileAsBase64 reads a file and returns its contents as a base64-encoded string.
func readFileAsBase64(filePath string) (string, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return "", fmt.Errorf("failed to read file %s: %w", filePath, err)
	}
	return base64.StdEncoding.EncodeToString(data), nil
}

// truncate shortens a string for logging.
func truncate(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}
