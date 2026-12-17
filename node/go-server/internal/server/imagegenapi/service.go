// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package imagegenapi provides the extracted ImageGen v1 HTTP service.
//
// Endpoints:
//
//	POST   /v1/imagegen/generate       - Generate images (SSE streaming progress)
//	GET    /v1/imagegen/models         - List available models by provider
//	GET    /v1/imagegen/providers      - Get provider status
//	PUT    /v1/imagegen/models/active  - Set active model
//	GET    /v1/imagegen/config         - Get current config
//	PUT    /v1/imagegen/config         - Update config
//	POST   /v1/imagegen/enhance-prompt - Enhance prompt via LLM
//
// SSE Events (for /generate):
//
//	imagegen_start    -> {generation_id, provider, model, prompt}
//	imagegen_progress -> {generation_id, step, total_steps, progress, preview_url}
//	imagegen_complete -> {generation_id, images, seed, duration}
//	imagegen_error    -> {generation_id, error}
package imagegenapi

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/jeranaias/mycelium/internal/httputil"
	"github.com/jeranaias/mycelium/internal/imagegen"
	"github.com/jeranaias/mycelium/internal/security"
)

// maxRequestBodySize is the maximum size for request bodies (1 MB).
const maxRequestBodySize = 1 << 20

// =============================================================================
// SERVICE
// =============================================================================

// Service provides ImageGen v1 HTTP handlers.
type Service struct {
	imagegenService *imagegen.Service
}

// NewService creates a new ImageGen v1 service.
func NewService(imagegenSvc *imagegen.Service) *Service {
	return &Service{
		imagegenService: imagegenSvc,
	}
}

// RegisterRoutes registers all ImageGen v1 routes on the given mux.
func (svc *Service) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/imagegen/generate", svc.handleImageGenGenerate)
	mux.HandleFunc("GET /v1/imagegen/models", svc.handleImageGenListModels)
	mux.HandleFunc("GET /v1/imagegen/providers", svc.handleImageGenProviders)
	mux.HandleFunc("PUT /v1/imagegen/models/active", svc.handleImageGenSetActiveModel)
	mux.HandleFunc("GET /v1/imagegen/config", svc.handleImageGenGetConfig)
	mux.HandleFunc("PUT /v1/imagegen/config", svc.handleImageGenUpdateConfig)
	mux.HandleFunc("POST /v1/imagegen/enhance-prompt", svc.handleImageGenEnhancePrompt)

	mux.HandleFunc("POST /api/v1/imagegen/generate", svc.handleImageGenGenerate)
	mux.HandleFunc("GET /api/v1/imagegen/models", svc.handleImageGenListModels)
	mux.HandleFunc("GET /api/v1/imagegen/providers", svc.handleImageGenProviders)
	mux.HandleFunc("PUT /api/v1/imagegen/models/active", svc.handleImageGenSetActiveModel)
	mux.HandleFunc("GET /api/v1/imagegen/config", svc.handleImageGenGetConfig)
	mux.HandleFunc("PUT /api/v1/imagegen/config", svc.handleImageGenUpdateConfig)
	mux.HandleFunc("POST /api/v1/imagegen/enhance-prompt", svc.handleImageGenEnhancePrompt)
}

// =============================================================================
// REQUEST TYPES
// =============================================================================

// generateRequest is the JSON body for POST /v1/imagegen/generate.
type generateRequest struct {
	Prompt            string                `json:"prompt"`
	NegativePrompt    string                `json:"negative_prompt,omitempty"`
	Width             int                   `json:"width,omitempty"`
	Height            int                   `json:"height,omitempty"`
	Steps             int                   `json:"steps,omitempty"`
	CFGScale          float64               `json:"cfg_scale,omitempty"`
	Seed              int64                 `json:"seed,omitempty"`
	Sampler           string                `json:"sampler,omitempty"`
	Model             string                `json:"model,omitempty"`
	BatchSize         int                   `json:"batch_size,omitempty"`
	Provider          imagegen.ProviderType `json:"provider,omitempty"`
	SourceImagePath   string                `json:"source_image_path,omitempty"`
	DenoisingStrength float64               `json:"denoising_strength,omitempty"`
}

// =============================================================================
// HELPERS
// =============================================================================

// getService returns the imagegen service or writes an error if it is nil.
func (svc *Service) getService(w http.ResponseWriter, r *http.Request) *imagegen.Service {
	if svc.imagegenService == nil {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:     "about:blank",
			Title:    "Service Unavailable",
			Status:   http.StatusServiceUnavailable,
			Detail:   "Image generation service not configured",
			Instance: r.URL.Path,
		})
		return nil
	}
	return svc.imagegenService
}

// detectClassificationFromRequest extracts classification from request headers.
// SECURITY: On parse error, default to CUI (fail-safe) — never silently
// downgrade a malformed header to UNCLASSIFIED as that could leak data.
func detectClassificationFromRequest(r *http.Request) security.ClassificationLevel {
	headerClassification := r.Header.Get("X-Classification")
	if headerClassification == "" {
		return security.ClassificationUnclassified
	}
	parsed, err := security.ParseClassification(headerClassification)
	if err != nil {
		log.Printf("CLASSIFICATION_PARSE_ERR | header=%q err=%v defaulting=CUI", headerClassification, err)
		return security.ClassificationCUI
	}
	return parsed.Level
}

// writeSSEEvent writes a named SSE event with JSON data.
func writeSSEEvent(w http.ResponseWriter, flusher http.Flusher, event string, data interface{}) {
	jsonData, err := json.Marshal(data)
	if err != nil {
		log.Printf("SSE_MARSHAL_ERROR | event=%s err=%v", event, err)
		return
	}
	fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, string(jsonData))
	flusher.Flush()
}

// =============================================================================
// POST /v1/imagegen/generate - Generate images (SSE streaming)
// =============================================================================

func (svc *Service) handleImageGenGenerate(w http.ResponseWriter, r *http.Request) {
	igSvc := svc.getService(w, r)
	if igSvc == nil {
		return
	}

	// Classification enforcement: block SECRET+ content (NIST AC-4).
	classification := detectClassificationFromRequest(r)
	if classification >= security.ClassificationSecret {
		httputil.WriteProblem(w, httputil.ProblemAuthorizationClassificationBlock(
			"Image generation is not available for SECRET+ classified content (NIST AC-4)"))
		return
	}

	// Limit and parse request body.
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodySize)
	var req generateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidBody(err))
		return
	}

	// Convert to internal request type.
	genReq := imagegen.GenerationRequest{
		Prompt:            req.Prompt,
		NegativePrompt:    req.NegativePrompt,
		Width:             req.Width,
		Height:            req.Height,
		Steps:             req.Steps,
		CFGScale:          req.CFGScale,
		Seed:              req.Seed,
		Sampler:           req.Sampler,
		Model:             req.Model,
		BatchSize:         req.BatchSize,
		Provider:          req.Provider,
		SourceImagePath:   req.SourceImagePath,
		DenoisingStrength: req.DenoisingStrength,
	}

	// Set up SSE streaming.
	flusher, ok := w.(http.Flusher)
	if !ok {
		httputil.WriteProblem(w, httputil.ProblemServerInternal(fmt.Errorf("streaming not supported")))
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	genID := fmt.Sprintf("igen_%d", time.Now().UnixNano())

	// Send start event.
	writeSSEEvent(w, flusher, "imagegen_start", map[string]interface{}{
		"generation_id": genID,
		"provider":      req.Provider,
		"model":         req.Model,
		"prompt":        req.Prompt,
	})

	// Create cancellable context.
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()

	// Progress callback sends SSE events.
	onProgress := func(p imagegen.GenerationProgress) {
		writeSSEEvent(w, flusher, "imagegen_progress", map[string]interface{}{
			"generation_id": genID,
			"step":          p.Step,
			"total_steps":   p.TotalSteps,
			"progress":      p.Progress,
			"preview_url":   p.PreviewURL,
		})
	}

	// Execute generation.
	result, err := igSvc.Generate(ctx, genReq, onProgress)
	if err != nil {
		log.Printf("IMAGEGEN_ERROR | gen=%s err=%v", genID, err)
		writeSSEEvent(w, flusher, "imagegen_error", map[string]interface{}{
			"generation_id": genID,
			"error":         err.Error(),
		})
		return
	}

	// Build image response.
	imageResults := make([]map[string]interface{}, 0, len(result.Images))
	for _, img := range result.Images {
		imageResults = append(imageResults, map[string]interface{}{
			"file_id": img.FileID,
			"width":   img.Width,
			"height":  img.Height,
			"index":   img.Index,
		})
	}

	// Send completion event.
	writeSSEEvent(w, flusher, "imagegen_complete", map[string]interface{}{
		"generation_id": genID,
		"images":        imageResults,
		"seed":          result.Seed,
		"duration":      result.Duration.Milliseconds(),
		"provider":      result.Provider,
		"model":         result.Model,
	})
}

// =============================================================================
// GET /v1/imagegen/models - List available models
// =============================================================================

func (svc *Service) handleImageGenListModels(w http.ResponseWriter, r *http.Request) {
	igSvc := svc.getService(w, r)
	if igSvc == nil {
		return
	}

	models, err := igSvc.ListModels(r.Context())
	if err != nil {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:     "about:blank",
			Title:    "Bad Gateway",
			Status:   http.StatusBadGateway,
			Detail:   "Failed to list models: " + err.Error(),
			Instance: r.URL.Path,
		})
		return
	}

	// Convert map keys to strings for JSON serialization.
	result := make(map[string][]imagegen.ModelInfo)
	for provider, modelList := range models {
		result[string(provider)] = modelList
	}

	httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"models": result,
	})
}

// =============================================================================
// GET /v1/imagegen/providers - Get provider status
// =============================================================================

func (svc *Service) handleImageGenProviders(w http.ResponseWriter, r *http.Request) {
	igSvc := svc.getService(w, r)
	if igSvc == nil {
		return
	}

	statuses, err := igSvc.GetProviderStatus(r.Context())
	if err != nil {
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"providers": statuses,
	})
}

// =============================================================================
// PUT /v1/imagegen/models/active - Set active model
// =============================================================================

func (svc *Service) handleImageGenSetActiveModel(w http.ResponseWriter, r *http.Request) {
	igSvc := svc.getService(w, r)
	if igSvc == nil {
		return
	}

	// Limit request body size to prevent DoS.
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodySize)

	var req struct {
		Provider imagegen.ProviderType `json:"provider"`
		Model    string                `json:"model"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidBody(err))
		return
	}

	if req.Model == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("model", "model is required"))
		return
	}

	if req.Provider == "" {
		req.Provider = igSvc.GetConfig().DefaultProvider
	}

	if err := igSvc.SetModel(r.Context(), req.Provider, req.Model); err != nil {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:     "about:blank",
			Title:    "Bad Gateway",
			Status:   http.StatusBadGateway,
			Detail:   "Failed to set model: " + err.Error(),
			Instance: r.URL.Path,
		})
		return
	}

	httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"provider": req.Provider,
		"model":    req.Model,
		"status":   "active",
	})
}

// =============================================================================
// GET /v1/imagegen/config - Get current config
// =============================================================================

func (svc *Service) handleImageGenGetConfig(w http.ResponseWriter, r *http.Request) {
	igSvc := svc.getService(w, r)
	if igSvc == nil {
		return
	}

	cfg := igSvc.GetConfig()
	httputil.WriteJSON(w, http.StatusOK, cfg)
}

// =============================================================================
// PUT /v1/imagegen/config - Update config
// =============================================================================

func (svc *Service) handleImageGenUpdateConfig(w http.ResponseWriter, r *http.Request) {
	igSvc := svc.getService(w, r)
	if igSvc == nil {
		return
	}

	// Limit request body size to prevent DoS.
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodySize)

	var cfg imagegen.Config
	if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidBody(err))
		return
	}

	igSvc.UpdateConfig(cfg)
	log.Printf("IMAGEGEN_CONFIG | updated config")

	httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"status": "updated",
		"config": igSvc.GetConfig(),
	})
}

// =============================================================================
// POST /v1/imagegen/enhance-prompt - Enhance prompt via LLM
// =============================================================================

func (svc *Service) handleImageGenEnhancePrompt(w http.ResponseWriter, r *http.Request) {
	igSvc := svc.getService(w, r)
	if igSvc == nil {
		return
	}

	// Limit request body size to prevent DoS.
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodySize)

	var req struct {
		Prompt string `json:"prompt"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidBody(err))
		return
	}

	if req.Prompt == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("prompt", "prompt is required"))
		return
	}

	enhanced, err := igSvc.EnhancePrompt(r.Context(), req.Prompt, "")
	if err != nil {
		log.Printf("IMAGEGEN_ENHANCE_ERR | err=%v (falling back to original)", err)
		// Return original prompt on error — non-fatal.
		httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
			"original": req.Prompt,
			"enhanced": req.Prompt,
			"error":    err.Error(),
		})
		return
	}

	httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"original": req.Prompt,
		"enhanced": enhanced,
	})
}
