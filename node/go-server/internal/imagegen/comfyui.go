// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
// SPDX-License-Identifier: LicenseRef-Proprietary

package imagegen

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// COMFYUI PROVIDER
// ============================================================================

// ComfyUIProvider implements ImageGenProvider for ComfyUI's REST API.
// ComfyUI uses a node-graph workflow system; we build workflows programmatically.
type ComfyUIProvider struct {
	baseURL    string
	httpClient *http.Client
	fileStore  FileStorer
	clientID   string // unique client identifier for websocket/polling
}

// NewComfyUIProvider creates a ComfyUI provider targeting the given base URL.
func NewComfyUIProvider(baseURL string, fileStore FileStorer) *ComfyUIProvider {
	return &ComfyUIProvider{
		baseURL: strings.TrimRight(baseURL, "/"),
		httpClient: &http.Client{
			Timeout: 5 * time.Minute, // generation can be slow
		},
		fileStore: fileStore,
		clientID:  generateID("rigrun_"),
	}
}

// Name returns ProviderComfyUI.
func (p *ComfyUIProvider) Name() ProviderType {
	return ProviderComfyUI
}

// IsAvailable checks if ComfyUI is reachable via GET /system_stats.
func (p *ComfyUIProvider) IsAvailable(ctx context.Context) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL+"/system_stats", nil)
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

// Generate builds a ComfyUI workflow, submits it, polls for completion,
// and downloads the resulting images.
func (p *ComfyUIProvider) Generate(ctx context.Context, req GenerationRequest, onProgress func(GenerationProgress)) (*GenerationResult, error) {
	startTime := time.Now()
	genID := generateID("gen_")

	// Build the workflow JSON
	var workflow map[string]interface{}
	if req.IsImg2Img() {
		return nil, fmt.Errorf("img2img is not yet supported for ComfyUI provider")
	}
	workflow = p.buildTxt2ImgWorkflow(req)

	// Submit the prompt
	promptID, err := p.submitPrompt(ctx, workflow)
	if err != nil {
		return nil, fmt.Errorf("failed to submit prompt: %w", err)
	}

	log.Printf("IMAGEGEN_COMFYUI | gen=%s prompt_id=%s submitted", genID, promptID)

	// Poll for completion
	result, err := p.pollForCompletion(ctx, promptID, req.Steps, onProgress)
	if err != nil {
		return nil, fmt.Errorf("generation failed: %w", err)
	}

	// Download and save images
	images, err := p.downloadImages(ctx, result, genID)
	if err != nil {
		return nil, fmt.Errorf("failed to download images: %w", err)
	}

	// Extract seed from the result
	seed := p.extractSeed(result)

	return &GenerationResult{
		ID:       genID,
		Images:   images,
		Seed:     seed,
		Model:    req.Model,
		Duration: time.Since(startTime),
		Provider: ProviderComfyUI,
	}, nil
}

// ListModels queries ComfyUI for available checkpoints via GET /object_info/CheckpointLoaderSimple.
func (p *ComfyUIProvider) ListModels(ctx context.Context) ([]ModelInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL+"/object_info/CheckpointLoaderSimple", nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := p.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to query ComfyUI object_info: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return nil, fmt.Errorf("ComfyUI object_info returned %d: %s", resp.StatusCode, string(body))
	}

	// ComfyUI returns: {"CheckpointLoaderSimple": {"input": {"required": {"ckpt_name": [["model1.safetensors", ...]]}}}}
	var objInfo map[string]struct {
		Input struct {
			Required map[string]interface{} `json:"required"`
		} `json:"input"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&objInfo); err != nil {
		return nil, fmt.Errorf("failed to decode object_info: %w", err)
	}

	loader, ok := objInfo["CheckpointLoaderSimple"]
	if !ok {
		return nil, fmt.Errorf("CheckpointLoaderSimple not found in object_info")
	}

	ckptNameRaw, ok := loader.Input.Required["ckpt_name"]
	if !ok {
		return nil, fmt.Errorf("ckpt_name not found in CheckpointLoaderSimple inputs")
	}

	// ckpt_name is an array where the first element is the list of model names
	ckptNameArr, ok := ckptNameRaw.([]interface{})
	if !ok || len(ckptNameArr) == 0 {
		return nil, fmt.Errorf("unexpected ckpt_name format")
	}

	modelNames, ok := ckptNameArr[0].([]interface{})
	if !ok {
		return nil, fmt.Errorf("unexpected ckpt_name list format")
	}

	models := make([]ModelInfo, 0, len(modelNames))
	for _, nameRaw := range modelNames {
		name, ok := nameRaw.(string)
		if !ok {
			continue
		}
		models = append(models, ModelInfo{
			Name:     name,
			Filename: name,
			Type:     "checkpoint",
		})
	}

	return models, nil
}

// GetStatus returns ComfyUI system status via GET /system_stats.
func (p *ComfyUIProvider) GetStatus(ctx context.Context) (*ProviderStatus, error) {
	status := &ProviderStatus{
		Provider: ProviderComfyUI,
		URL:      p.baseURL,
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL+"/system_stats", nil)
	if err != nil {
		return status, fmt.Errorf("failed to create request: %w", err)
	}

	resp, err := p.httpClient.Do(req)
	if err != nil {
		status.Available = false
		return status, nil
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		status.Available = false
		return status, nil
	}

	status.Available = true

	// Parse system_stats for GPU info
	var sysStats struct {
		System struct {
			OS             string `json:"os"`
			PythonVersion  string `json:"python_version"`
			EmbeddedPython bool   `json:"embedded_python"`
		} `json:"system"`
		Devices []struct {
			Name             string `json:"name"`
			Type             string `json:"type"`
			VRAM             int64  `json:"vram_total"`
			VRAMFree         int64  `json:"vram_free"`
			TorchVRAMTotal   int64  `json:"torch_vram_total"`
			TorchVRAMFree    int64  `json:"torch_vram_free"`
		} `json:"devices"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&sysStats); err == nil {
		if len(sysStats.Devices) > 0 {
			dev := sysStats.Devices[0]
			vramGB := float64(dev.VRAM) / (1024 * 1024 * 1024)
			freeGB := float64(dev.VRAMFree) / (1024 * 1024 * 1024)
			status.GPUInfo = fmt.Sprintf("%s (%.1f GB total, %.1f GB free)", dev.Name, vramGB, freeGB)
		}
	}

	// Get available models
	models, err := p.ListModels(ctx)
	if err == nil {
		status.Models = models
	}

	return status, nil
}

// SetModel is a no-op for ComfyUI since the model is specified per-workflow.
// The model name is embedded in the workflow JSON at generation time.
func (p *ComfyUIProvider) SetModel(_ context.Context, _ string) error {
	// ComfyUI loads models per-workflow via CheckpointLoaderSimple node.
	// No global model switch is needed.
	return nil
}

// ============================================================================
// WORKFLOW BUILDERS
// ============================================================================

// buildTxt2ImgWorkflow constructs a ComfyUI API workflow for text-to-image generation.
// Pipeline: CheckpointLoaderSimple -> CLIPTextEncode (pos/neg) -> KSampler -> VAEDecode -> SaveImage
func (p *ComfyUIProvider) buildTxt2ImgWorkflow(req GenerationRequest) map[string]interface{} {
	// Use default model name if none specified
	modelName := req.Model
	if modelName == "" {
		modelName = "v1-5-pruned-emaonly.safetensors"
	}

	// Map sampler names to ComfyUI sampler/scheduler pairs
	samplerName, schedulerName := p.mapSampler(req.Sampler)

	workflow := map[string]interface{}{
		// Node 1: CheckpointLoaderSimple
		"1": map[string]interface{}{
			"class_type": "CheckpointLoaderSimple",
			"inputs": map[string]interface{}{
				"ckpt_name": modelName,
			},
		},
		// Node 2: CLIPTextEncode (positive prompt)
		"2": map[string]interface{}{
			"class_type": "CLIPTextEncode",
			"inputs": map[string]interface{}{
				"text": req.Prompt,
				"clip": []interface{}{"1", 1}, // from checkpoint loader, CLIP output
			},
		},
		// Node 3: CLIPTextEncode (negative prompt)
		"3": map[string]interface{}{
			"class_type": "CLIPTextEncode",
			"inputs": map[string]interface{}{
				"text": req.NegativePrompt,
				"clip": []interface{}{"1", 1},
			},
		},
		// Node 4: EmptyLatentImage
		"4": map[string]interface{}{
			"class_type": "EmptyLatentImage",
			"inputs": map[string]interface{}{
				"width":      req.Width,
				"height":     req.Height,
				"batch_size": req.BatchSize,
			},
		},
		// Node 5: KSampler
		"5": map[string]interface{}{
			"class_type": "KSampler",
			"inputs": map[string]interface{}{
				"model":         []interface{}{"1", 0}, // from checkpoint loader, MODEL output
				"positive":      []interface{}{"2", 0}, // from positive CLIPTextEncode
				"negative":      []interface{}{"3", 0}, // from negative CLIPTextEncode
				"latent_image":  []interface{}{"4", 0}, // from EmptyLatentImage
				"seed":          req.Seed,
				"steps":         req.Steps,
				"cfg":           req.CFGScale,
				"sampler_name":  samplerName,
				"scheduler":     schedulerName,
				"denoise":       1.0, // full denoise for txt2img
			},
		},
		// Node 6: VAEDecode
		"6": map[string]interface{}{
			"class_type": "VAEDecode",
			"inputs": map[string]interface{}{
				"samples": []interface{}{"5", 0}, // from KSampler
				"vae":     []interface{}{"1", 2}, // from checkpoint loader, VAE output
			},
		},
		// Node 7: SaveImage
		"7": map[string]interface{}{
			"class_type": "SaveImage",
			"inputs": map[string]interface{}{
				"images":          []interface{}{"6", 0}, // from VAEDecode
				"filename_prefix": "rigrun",
			},
		},
	}

	return workflow
}

// mapSampler converts a generic sampler name to ComfyUI sampler/scheduler pair.
func (p *ComfyUIProvider) mapSampler(sampler string) (samplerName, schedulerName string) {
	switch strings.ToLower(sampler) {
	case "euler_a", "euler_ancestral":
		return "euler_ancestral", "normal"
	case "euler":
		return "euler", "normal"
	case "dpm++_2m":
		return "dpmpp_2m", "normal"
	case "dpm++_2m_karras":
		return "dpmpp_2m", "karras"
	case "dpm++_sde":
		return "dpmpp_sde", "normal"
	case "dpm++_sde_karras":
		return "dpmpp_sde", "karras"
	case "ddim":
		return "ddim", "normal"
	case "uni_pc":
		return "uni_pc", "normal"
	case "lcm":
		return "lcm", "normal"
	default:
		return "euler_ancestral", "normal"
	}
}

// ============================================================================
// PROMPT SUBMISSION & POLLING
// ============================================================================

// submitPrompt sends a workflow to ComfyUI's /prompt endpoint and returns the prompt ID.
func (p *ComfyUIProvider) submitPrompt(ctx context.Context, workflow map[string]interface{}) (string, error) {
	payload := map[string]interface{}{
		"prompt":    workflow,
		"client_id": p.clientID,
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("failed to marshal workflow: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/prompt", strings.NewReader(string(body)))
	if err != nil {
		return "", fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := p.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("failed to submit prompt: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return "", fmt.Errorf("ComfyUI prompt returned %d: %s", resp.StatusCode, string(respBody))
	}

	var result struct {
		PromptID string `json:"prompt_id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", fmt.Errorf("failed to decode prompt response: %w", err)
	}

	if result.PromptID == "" {
		return "", fmt.Errorf("ComfyUI returned empty prompt_id")
	}

	return result.PromptID, nil
}

// comfyHistoryEntry represents a single prompt's history in ComfyUI.
type comfyHistoryEntry struct {
	Status struct {
		StatusStr string `json:"status_str"`
		Completed bool   `json:"completed"`
	} `json:"status"`
	Outputs map[string]struct {
		Images []struct {
			Filename  string `json:"filename"`
			Subfolder string `json:"subfolder"`
			Type      string `json:"type"`
		} `json:"images"`
	} `json:"outputs"`
}

// pollForCompletion polls GET /history/{prompt_id} until the generation completes.
func (p *ComfyUIProvider) pollForCompletion(ctx context.Context, promptID string, totalSteps int, onProgress func(GenerationProgress)) (*comfyHistoryEntry, error) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	// Also poll /queue for progress estimation
	progressPollCount := 0

	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
			progressPollCount++

			// Check progress via /queue endpoint
			if onProgress != nil && progressPollCount%2 == 0 {
				p.pollProgress(ctx, onProgress, totalSteps)
			}

			// Check completion via /history
			entry, done, err := p.checkHistory(ctx, promptID)
			if err != nil {
				return nil, err
			}
			if done {
				return entry, nil
			}
		}
	}
}

// checkHistory queries GET /history/{prompt_id} and returns whether the prompt is done.
func (p *ComfyUIProvider) checkHistory(ctx context.Context, promptID string) (*comfyHistoryEntry, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL+"/history/"+promptID, nil)
	if err != nil {
		return nil, false, fmt.Errorf("failed to create history request: %w", err)
	}

	resp, err := p.httpClient.Do(req)
	if err != nil {
		return nil, false, fmt.Errorf("failed to poll history: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("history endpoint returned %d", resp.StatusCode)
	}

	var history map[string]comfyHistoryEntry
	if err := json.NewDecoder(resp.Body).Decode(&history); err != nil {
		return nil, false, fmt.Errorf("failed to decode history: %w", err)
	}

	entry, ok := history[promptID]
	if !ok {
		// Not in history yet — still queued or running
		return nil, false, nil
	}

	if entry.Status.Completed {
		return &entry, true, nil
	}

	// Check for error status
	if entry.Status.StatusStr == "error" {
		return nil, false, fmt.Errorf("ComfyUI generation failed with error status")
	}

	return nil, false, nil
}

// pollProgress queries the ComfyUI /queue endpoint to estimate progress.
func (p *ComfyUIProvider) pollProgress(ctx context.Context, onProgress func(GenerationProgress), totalSteps int) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL+"/queue", nil)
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

	var queue struct {
		QueueRunning []interface{} `json:"queue_running"`
		QueuePending []interface{} `json:"queue_pending"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&queue); err != nil {
		return
	}

	// If nothing is running and nothing is pending, we're likely done
	running := len(queue.QueueRunning)
	pending := len(queue.QueuePending)

	if running > 0 {
		// Estimate progress based on queue position
		// This is approximate — ComfyUI doesn't expose per-step progress via REST
		progress := 0.5 // Generic "in progress" estimate
		onProgress(GenerationProgress{
			Step:       int(progress * float64(totalSteps)),
			TotalSteps: totalSteps,
			Progress:   progress,
		})
	} else if pending == 0 {
		onProgress(GenerationProgress{
			Step:       totalSteps,
			TotalSteps: totalSteps,
			Progress:   1.0,
		})
	}
}

// ============================================================================
// IMAGE DOWNLOAD
// ============================================================================

// downloadImages fetches generated images from ComfyUI and saves them via FileStorer.
func (p *ComfyUIProvider) downloadImages(ctx context.Context, entry *comfyHistoryEntry, genID string) ([]GeneratedImage, error) {
	var images []GeneratedImage
	index := 0

	for _, output := range entry.Outputs {
		for _, img := range output.Images {
			// Build the view URL with query parameters
			viewURL := fmt.Sprintf("%s/view?filename=%s&subfolder=%s&type=%s",
				p.baseURL,
				url.QueryEscape(img.Filename),
				url.QueryEscape(img.Subfolder),
				url.QueryEscape(img.Type),
			)

			req, err := http.NewRequestWithContext(ctx, http.MethodGet, viewURL, nil)
			if err != nil {
				return nil, fmt.Errorf("failed to create view request for %s: %w", img.Filename, err)
			}

			resp, err := p.httpClient.Do(req)
			if err != nil {
				return nil, fmt.Errorf("failed to download image %s: %w", img.Filename, err)
			}

			data, err := io.ReadAll(io.LimitReader(resp.Body, 50*1024*1024)) // 50MB limit for images
			resp.Body.Close()
			if err != nil {
				return nil, fmt.Errorf("failed to read image data %s: %w", img.Filename, err)
			}

			if resp.StatusCode != http.StatusOK {
				return nil, fmt.Errorf("ComfyUI view returned %d for %s", resp.StatusCode, img.Filename)
			}

			// Determine MIME type from filename
			mimeType := "image/png"
			if strings.HasSuffix(strings.ToLower(img.Filename), ".jpg") || strings.HasSuffix(strings.ToLower(img.Filename), ".jpeg") {
				mimeType = "image/jpeg"
			} else if strings.HasSuffix(strings.ToLower(img.Filename), ".webp") {
				mimeType = "image/webp"
			}

			// Save via file store
			storageName := fmt.Sprintf("%s_%d.png", genID, index)
			fileID, filePath, err := p.fileStore.SaveFile(storageName, data, mimeType)
			if err != nil {
				return nil, fmt.Errorf("failed to save image %s: %w", img.Filename, err)
			}

			images = append(images, GeneratedImage{
				FileID:   fileID,
				FilePath: filePath,
				Width:    0, // ComfyUI doesn't return dimensions in the history; they match the request
				Height:   0,
				Index:    index,
			})
			index++
		}
	}

	if len(images) == 0 {
		return nil, fmt.Errorf("no images found in ComfyUI output")
	}

	return images, nil
}

// extractSeed attempts to extract the used seed from ComfyUI history output.
// ComfyUI doesn't always include the seed in history, so this is best-effort.
func (p *ComfyUIProvider) extractSeed(entry *comfyHistoryEntry) int64 {
	// The seed is part of the KSampler node input, which isn't in the history output.
	// If the user specified -1, ComfyUI picks a random seed internally.
	// We return -1 to indicate the seed is unknown from the history.
	return -1
}

// ============================================================================
// HELPERS
// ============================================================================

// comfyURL constructs a full URL for a ComfyUI endpoint.
func (p *ComfyUIProvider) comfyURL(path string) string {
	return p.baseURL + path
}

// parseInt64 safely parses an interface{} to int64.
func parseInt64(v interface{}) int64 {
	switch val := v.(type) {
	case float64:
		return int64(val)
	case int64:
		return val
	case int:
		return int64(val)
	case string:
		n, _ := strconv.ParseInt(val, 10, 64)
		return n
	default:
		return 0
	}
}
