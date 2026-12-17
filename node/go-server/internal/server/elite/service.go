// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package elite provides the extracted Elite-mode HTTP service, including
// model pool management, feedback/correction, dataset building, training
// jobs, evaluation runs, and A/B testing.
package elite

import (
	"encoding/json"
	"log"
	"net/http"
	"strconv"
	"sync"

	"github.com/jeranaias/mycelium/internal/feedback"
	"github.com/jeranaias/mycelium/internal/httputil"
	"github.com/jeranaias/mycelium/internal/modelpool"
	"github.com/jeranaias/mycelium/internal/training"
)

// maxRequestBodySize is the maximum size for request bodies (1 MB).
const maxRequestBodySize = 1 << 20

// =============================================================================
// IN-MEMORY FEEDBACK STORE
// =============================================================================

// feedbackEntry holds the rating for a single message.
type feedbackEntry struct {
	ConversationID string  `json:"conversation_id"`
	MessageID      string  `json:"message_id"`
	Rating         *string `json:"rating"` // "positive", "negative", or null (cleared)
}

// Package-level in-memory feedback data. Provides fast reads for non-Elite
// deployments; Elite deployments also persist to SQLite via feedback.Store.
var (
	feedbackData  = make(map[string]*feedbackEntry)
	feedbackMutex sync.RWMutex
)

// =============================================================================
// SERVICE
// =============================================================================

// Service provides Elite-mode HTTP handlers for model management, feedback,
// dataset building, training, evaluation, and A/B testing.
type Service struct {
	mu             sync.RWMutex
	modelPool      *modelpool.Pool
	orchestrator   *modelpool.Orchestrator
	feedbackStore  *feedback.Store
	datasetBuilder *training.DatasetBuilder
	trainer        *training.Trainer
	evaluator      *training.Evaluator
	abManager      *training.ABManager
}

// NewService creates a new Elite service. Any dependency may be nil; handlers
// will return appropriate "not available" responses when their dependency is
// missing.
func NewService(
	pool *modelpool.Pool,
	fbStore *feedback.Store,
	builder *training.DatasetBuilder,
	trainer *training.Trainer,
	evaluator *training.Evaluator,
	abMgr *training.ABManager,
) *Service {
	var orch *modelpool.Orchestrator
	if pool != nil {
		orch = modelpool.NewOrchestrator(pool)
	}
	return &Service{
		modelPool:      pool,
		orchestrator:   orch,
		feedbackStore:  fbStore,
		datasetBuilder: builder,
		trainer:        trainer,
		evaluator:      evaluator,
		abManager:      abMgr,
	}
}

// RegisterRoutes registers all Elite-mode routes on the given mux.
func (svc *Service) RegisterRoutes(mux *http.ServeMux) {
	// Conversation-scoped feedback & correction
	mux.HandleFunc("POST /api/v1/conversations/{id}/messages/{msgId}/feedback", svc.handleMessageFeedback)
	mux.HandleFunc("POST /api/v1/conversations/{id}/messages/{msgId}/correction", svc.handleMessageCorrection)

	// Model pool management
	mux.HandleFunc("GET /api/v1/elite/models", svc.handleEliteModels)
	mux.HandleFunc("GET /api/v1/elite/vram", svc.handleEliteVRAM)
	mux.HandleFunc("POST /api/v1/elite/models/load", svc.handleEliteLoadModel)
	mux.HandleFunc("POST /api/v1/elite/models/evict", svc.handleEliteEvictModel)

	// Feedback pipeline
	mux.HandleFunc("GET /api/v1/elite/feedback/stats", svc.handleEliteFeedbackStats)
	mux.HandleFunc("GET /api/v1/elite/feedback", svc.handleEliteFeedbackList)
	mux.HandleFunc("GET /api/v1/elite/feedback/trainable", svc.handleEliteTrainableList)

	// Dataset
	mux.HandleFunc("POST /api/v1/elite/dataset/build", svc.handleEliteDatasetBuild)
	mux.HandleFunc("GET /api/v1/elite/dataset/status", svc.handleEliteDatasetStatus)
	mux.HandleFunc("GET /api/v1/elite/dataset/preview", svc.handleEliteDatasetPreview)
	mux.HandleFunc("POST /api/v1/elite/dataset/export", svc.handleEliteDatasetExport)

	// Training jobs
	mux.HandleFunc("POST /api/v1/elite/training/start", svc.handleEliteTrainingStart)
	mux.HandleFunc("GET /api/v1/elite/training/status", svc.handleEliteTrainingStatus)
	mux.HandleFunc("POST /api/v1/elite/training/cancel", svc.handleEliteTrainingCancel)
	mux.HandleFunc("GET /api/v1/elite/training/history", svc.handleEliteTrainingHistory)
	mux.HandleFunc("POST /api/v1/elite/training/simpo", svc.handleStartSimPO)
	mux.HandleFunc("POST /api/v1/elite/training/grpo", svc.handleStartGRPO)
	mux.HandleFunc("GET /api/v1/elite/training/modes", svc.handleTrainingModes)

	// Mode orchestration
	mux.HandleFunc("POST /api/v1/elite/mode/switch", svc.handleModeSwitch)

	// Stubs for future features
	mux.HandleFunc("GET /api/v1/elite/reward/scores", svc.handleRewardScores)
	mux.HandleFunc("POST /api/v1/elite/rag/ingest", svc.handleRAGIngest)

	// Evaluation
	mux.HandleFunc("POST /api/v1/elite/eval/run", svc.handleEliteEvalRun)
	mux.HandleFunc("GET /api/v1/elite/eval/results", svc.handleEliteEvalResults)

	// A/B testing
	mux.HandleFunc("POST /api/v1/elite/ab/configure", svc.handleEliteABConfigure)
	mux.HandleFunc("GET /api/v1/elite/ab/status", svc.handleEliteABStatus)
	mux.HandleFunc("POST /api/v1/elite/ab/promote", svc.handleEliteABPromote)
}

// =============================================================================
// REQUEST TYPES
// =============================================================================

// feedbackRequest matches the JSON body sent by the frontend.
type feedbackRequest struct {
	Rating *string `json:"rating"` // "positive" | "negative" | null
}

// correctionRequest is the JSON body for submitting a correction.
type correctionRequest struct {
	Correction string `json:"correction"`
}

// =============================================================================
// MODEL POOL HANDLERS
// =============================================================================

// handleEliteModels returns loaded models with VRAM usage.
// GET /api/v1/elite/models
func (svc *Service) handleEliteModels(w http.ResponseWriter, r *http.Request) {
	if svc.modelPool == nil || !svc.modelPool.IsEnabled() {
		httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
			"enabled": false,
			"message": "Elite mode is not enabled",
		})
		return
	}

	status, err := svc.modelPool.Status(r.Context())
	if err != nil {
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	httputil.WriteJSON(w, http.StatusOK, status)
}

// handleEliteVRAM returns VRAM usage breakdown.
// GET /api/v1/elite/vram
func (svc *Service) handleEliteVRAM(w http.ResponseWriter, r *http.Request) {
	if svc.modelPool == nil || !svc.modelPool.IsEnabled() {
		httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
			"enabled": false,
		})
		return
	}

	status, err := svc.modelPool.Status(r.Context())
	if err != nil {
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"total_vram_mb":    status.TotalVRAMMB,
		"used_vram_mb":     status.UsedVRAMMB,
		"free_vram_mb":     status.FreeMB,
		"reserved_vram_mb": status.ReservedMB,
		"model_count":      len(status.Models),
	})
}

// handleEliteLoadModel loads a model into VRAM.
// POST /api/v1/elite/models/load
// Body: {"model": "qwen3:72b"}
func (svc *Service) handleEliteLoadModel(w http.ResponseWriter, r *http.Request) {
	if svc.modelPool == nil || !svc.modelPool.IsEnabled() {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("elite", "Elite mode is not enabled"))
		return
	}

	var req struct {
		Model string `json:"model"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidBody(err))
		return
	}
	if req.Model == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("model", "model name is required"))
		return
	}

	if err := svc.modelPool.EnsureLoaded(r.Context(), req.Model); err != nil {
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"status": "loaded",
		"model":  req.Model,
	})
}

// handleEliteEvictModel evicts a model from VRAM.
// POST /api/v1/elite/models/evict
// Body: {"model": "qwen3:72b"}
func (svc *Service) handleEliteEvictModel(w http.ResponseWriter, r *http.Request) {
	if svc.modelPool == nil || !svc.modelPool.IsEnabled() {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("elite", "Elite mode is not enabled"))
		return
	}

	var req struct {
		Model string `json:"model"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidBody(err))
		return
	}
	if req.Model == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("model", "model name is required"))
		return
	}

	if err := svc.modelPool.Evict(r.Context(), req.Model); err != nil {
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"status": "evicted",
		"model":  req.Model,
	})
}

// =============================================================================
// FEEDBACK & CORRECTION HANDLERS
// =============================================================================

// handleMessageFeedback stores or clears feedback for a specific message.
//
//	POST /api/v1/conversations/{id}/messages/{msgId}/feedback
//	Body: {"rating": "positive"} or {"rating": "negative"} or {"rating": null}
func (svc *Service) handleMessageFeedback(w http.ResponseWriter, r *http.Request) {
	convID := r.PathValue("id")
	msgID := r.PathValue("msgId")

	if convID == "" || msgID == "" {
		httputil.WriteJSON(w, http.StatusBadRequest, map[string]string{
			"error": "conversation id and message id are required",
		})
		return
	}

	// Limit request body size to prevent DoS.
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodySize)

	var req feedbackRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.WriteJSON(w, http.StatusBadRequest, map[string]string{
			"error": "invalid request body",
		})
		return
	}

	// Validate rating value: must be "positive", "negative", or null (to clear).
	if req.Rating != nil && *req.Rating != "positive" && *req.Rating != "negative" {
		httputil.WriteJSON(w, http.StatusBadRequest, map[string]string{
			"error": "rating must be 'positive', 'negative', or null",
		})
		return
	}

	feedbackMutex.Lock()
	if req.Rating == nil {
		// Clear feedback
		delete(feedbackData, msgID)
	} else {
		// Cap size to prevent unbounded growth (evict one arbitrary entry).
		if len(feedbackData) > 10000 {
			for k := range feedbackData {
				delete(feedbackData, k)
				break
			}
		}
		feedbackData[msgID] = &feedbackEntry{
			ConversationID: convID,
			MessageID:      msgID,
			Rating:         req.Rating,
		}
	}
	feedbackMutex.Unlock()

	// Persist to SQLite if feedback store is available (Elite mode).
	svc.mu.RLock()
	fbStore := svc.feedbackStore
	svc.mu.RUnlock()

	if fbStore != nil {
		if req.Rating == nil {
			_ = fbStore.DeleteFeedback(r.Context(), msgID)
		} else {
			_ = fbStore.SaveFeedback(r.Context(), convID, msgID, *req.Rating, "", "", "")
		}
	}

	httputil.WriteJSON(w, http.StatusOK, map[string]string{
		"status":     "ok",
		"message_id": msgID,
	})
}

// handleMessageCorrection stores a user's preferred response for a message.
// This is used when the user clicks thumbs-down and provides a better answer.
//
//	POST /api/v1/conversations/{id}/messages/{msgId}/correction
//	Body: {"correction": "The correct answer is..."}
func (svc *Service) handleMessageCorrection(w http.ResponseWriter, r *http.Request) {
	convID := r.PathValue("id")
	msgID := r.PathValue("msgId")

	if convID == "" || msgID == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("id", "conversation id and message id are required"))
		return
	}

	svc.mu.RLock()
	fbStore := svc.feedbackStore
	svc.mu.RUnlock()

	if fbStore == nil {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("elite", "Feedback store is not available"))
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodySize)

	var req correctionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidBody(err))
		return
	}
	if req.Correction == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("correction", "correction text is required"))
		return
	}

	if err := fbStore.SaveCorrection(r.Context(), convID, msgID, req.Correction); err != nil {
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	httputil.WriteJSON(w, http.StatusOK, map[string]string{
		"status":     "ok",
		"message_id": msgID,
	})
}

// =============================================================================
// ELITE FEEDBACK API (training pipeline endpoints)
// =============================================================================

// handleEliteFeedbackStats returns aggregate feedback statistics.
// GET /api/v1/elite/feedback/stats
func (svc *Service) handleEliteFeedbackStats(w http.ResponseWriter, r *http.Request) {
	svc.mu.RLock()
	fbStore := svc.feedbackStore
	svc.mu.RUnlock()

	if fbStore == nil {
		httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
			"enabled": false,
			"message": "Feedback store is not available",
		})
		return
	}

	stats, err := fbStore.Stats(r.Context())
	if err != nil {
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	httputil.WriteJSON(w, http.StatusOK, stats)
}

// handleEliteFeedbackList returns paginated feedback entries.
// GET /api/v1/elite/feedback?rating=positive&limit=50&offset=0
func (svc *Service) handleEliteFeedbackList(w http.ResponseWriter, r *http.Request) {
	svc.mu.RLock()
	fbStore := svc.feedbackStore
	svc.mu.RUnlock()

	if fbStore == nil {
		httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
			"enabled": false,
		})
		return
	}

	rating := r.URL.Query().Get("rating")
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))

	entries, err := fbStore.ListFeedback(r.Context(), rating, limit, offset)
	if err != nil {
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"entries": entries,
		"count":   len(entries),
	})
}

// handleEliteTrainableList returns entries suitable for training data.
// GET /api/v1/elite/feedback/trainable?limit=500&offset=0
func (svc *Service) handleEliteTrainableList(w http.ResponseWriter, r *http.Request) {
	svc.mu.RLock()
	fbStore := svc.feedbackStore
	svc.mu.RUnlock()

	if fbStore == nil {
		httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
			"enabled": false,
		})
		return
	}

	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))

	entries, err := fbStore.ListTrainable(r.Context(), limit, offset)
	if err != nil {
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"entries": entries,
		"count":   len(entries),
	})
}

// =============================================================================
// DATASET HANDLERS
// =============================================================================

// handleEliteDatasetBuild triggers a dataset build from all sources.
// POST /api/v1/elite/dataset/build
func (svc *Service) handleEliteDatasetBuild(w http.ResponseWriter, r *http.Request) {
	svc.mu.RLock()
	builder := svc.datasetBuilder
	svc.mu.RUnlock()

	if builder == nil {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("elite", "Dataset builder is not available"))
		return
	}

	status, err := builder.Build(r.Context())
	if err != nil {
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	httputil.WriteJSON(w, http.StatusOK, status)
}

// handleEliteDatasetStatus returns the status of the last build.
// GET /api/v1/elite/dataset/status
func (svc *Service) handleEliteDatasetStatus(w http.ResponseWriter, r *http.Request) {
	svc.mu.RLock()
	builder := svc.datasetBuilder
	svc.mu.RUnlock()

	if builder == nil {
		httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
			"enabled": false,
			"message": "Dataset builder is not available",
		})
		return
	}

	status := builder.LastBuild()
	if status == nil {
		httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
			"status":  "none",
			"message": "No build has been run yet",
		})
		return
	}

	httputil.WriteJSON(w, http.StatusOK, status)
}

// handleEliteDatasetPreview returns a paginated preview of dataset entries.
// GET /api/v1/elite/dataset/preview?offset=0&limit=20
func (svc *Service) handleEliteDatasetPreview(w http.ResponseWriter, r *http.Request) {
	svc.mu.RLock()
	builder := svc.datasetBuilder
	svc.mu.RUnlock()

	if builder == nil {
		httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
			"enabled": false,
		})
		return
	}

	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 20
	}

	page := builder.EntriesPage(offset, limit)
	total := len(builder.Entries())

	httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"entries": page,
		"total":   total,
		"offset":  offset,
		"limit":   limit,
	})
}

// handleEliteDatasetExport exports the dataset in the requested format.
// POST /api/v1/elite/dataset/export
// Body: {"format": "alpaca"} (or "sharegpt", "openai")
func (svc *Service) handleEliteDatasetExport(w http.ResponseWriter, r *http.Request) {
	svc.mu.RLock()
	builder := svc.datasetBuilder
	svc.mu.RUnlock()

	if builder == nil {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("elite", "Dataset builder is not available"))
		return
	}

	var req struct {
		Format string `json:"format"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidBody(err))
		return
	}

	format := training.ExportFormat(req.Format)
	switch format {
	case training.FormatAlpaca, training.FormatShareGPT, training.FormatOpenAI:
		// valid
	default:
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("format", "must be 'alpaca', 'sharegpt', or 'openai'"))
		return
	}

	entries := builder.Entries()
	if len(entries) == 0 {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("dataset", "No dataset entries. Run a build first."))
		return
	}

	w.Header().Set("Content-Type", "application/jsonl")
	w.Header().Set("Content-Disposition", "attachment; filename=rigrun-dataset.jsonl")
	w.WriteHeader(http.StatusOK)

	if err := training.Export(entries, format, w); err != nil {
		// Can't send error status after headers -- just log
		log.Printf("DATASET_EXPORT_ERR | format=%s error=%v", format, err)
	}
}

// =============================================================================
// TRAINING JOB HANDLERS
// =============================================================================

// handleEliteTrainingStart starts a new fine-tuning job.
// POST /api/v1/elite/training/start
// Body: TrainingConfig (optional -- uses defaults if empty)
func (svc *Service) handleEliteTrainingStart(w http.ResponseWriter, r *http.Request) {
	svc.mu.RLock()
	trainer := svc.trainer
	svc.mu.RUnlock()

	if trainer == nil {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("elite", "Trainer is not available"))
		return
	}

	config := training.DefaultTrainingConfig()
	// Allow partial override from request body
	if r.Body != nil && r.ContentLength > 0 {
		if err := json.NewDecoder(r.Body).Decode(&config); err != nil {
			httputil.WriteProblem(w, httputil.ProblemValidationInvalidBody(err))
			return
		}
	}

	job, err := trainer.StartJob(r.Context(), config)
	if err != nil {
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	httputil.WriteJSON(w, http.StatusAccepted, job)
}

// handleEliteTrainingStatus returns the status of the active training job.
// GET /api/v1/elite/training/status
func (svc *Service) handleEliteTrainingStatus(w http.ResponseWriter, r *http.Request) {
	svc.mu.RLock()
	trainer := svc.trainer
	svc.mu.RUnlock()

	if trainer == nil {
		httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
			"enabled": false,
			"message": "Trainer is not available",
		})
		return
	}

	job := trainer.ActiveJob()
	if job == nil {
		httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
			"status":  "idle",
			"message": "No active training job",
		})
		return
	}

	httputil.WriteJSON(w, http.StatusOK, job)
}

// handleEliteTrainingCancel cancels the active training job.
// POST /api/v1/elite/training/cancel
func (svc *Service) handleEliteTrainingCancel(w http.ResponseWriter, r *http.Request) {
	svc.mu.RLock()
	trainer := svc.trainer
	svc.mu.RUnlock()

	if trainer == nil {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("elite", "Trainer is not available"))
		return
	}

	if err := trainer.CancelJob(); err != nil {
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	httputil.WriteJSON(w, http.StatusOK, map[string]string{
		"status": "cancelled",
	})
}

// handleEliteTrainingHistory returns past training jobs.
// GET /api/v1/elite/training/history
func (svc *Service) handleEliteTrainingHistory(w http.ResponseWriter, r *http.Request) {
	svc.mu.RLock()
	trainer := svc.trainer
	svc.mu.RUnlock()

	if trainer == nil {
		httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
			"enabled": false,
		})
		return
	}

	history := trainer.JobHistory()
	httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"jobs":  history,
		"count": len(history),
	})
}

// =============================================================================
// EVALUATION HANDLERS
// =============================================================================

// handleEliteEvalRun starts an evaluation run for a model.
// POST /api/v1/elite/eval/run
// Body: {"model": "qwen3:14b", "model_size_b": 14}
func (svc *Service) handleEliteEvalRun(w http.ResponseWriter, r *http.Request) {
	svc.mu.RLock()
	evaluator := svc.evaluator
	svc.mu.RUnlock()

	if evaluator == nil {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("elite", "Evaluator is not available"))
		return
	}

	var req struct {
		Model      string `json:"model"`
		ModelSizeB int    `json:"model_size_b"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidBody(err))
		return
	}
	if req.Model == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("model", "model is required"))
		return
	}
	if req.ModelSizeB <= 0 {
		req.ModelSizeB = 8 // default
	}

	if evaluator.IsRunning() {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("eval", "An evaluation is already running"))
		return
	}

	// Run in background
	go func() {
		evaluator.RunEvaluation(r.Context(), req.Model, req.ModelSizeB)
	}()

	httputil.WriteJSON(w, http.StatusAccepted, map[string]interface{}{
		"status":  "started",
		"model":   req.Model,
		"prompts": evaluator.PromptCount(),
	})
}

// handleEliteEvalResults returns evaluation results.
// GET /api/v1/elite/eval/results
func (svc *Service) handleEliteEvalResults(w http.ResponseWriter, r *http.Request) {
	svc.mu.RLock()
	evaluator := svc.evaluator
	svc.mu.RUnlock()

	if evaluator == nil {
		httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
			"enabled": false,
		})
		return
	}

	results := evaluator.Results()
	httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"running": evaluator.IsRunning(),
		"results": results,
	})
}

// =============================================================================
// A/B TESTING HANDLERS
// =============================================================================

// handleEliteABConfigure sets up a new A/B test.
// POST /api/v1/elite/ab/configure
// Body: {"model_a": "qwen3:14b", "model_b": "rigrun-elite:v1", "split_pct": 20}
func (svc *Service) handleEliteABConfigure(w http.ResponseWriter, r *http.Request) {
	svc.mu.RLock()
	abManager := svc.abManager
	svc.mu.RUnlock()

	if abManager == nil {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("elite", "A/B testing is not available"))
		return
	}

	var req struct {
		ModelA   string `json:"model_a"`
		ModelB   string `json:"model_b"`
		SplitPct int    `json:"split_pct"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidBody(err))
		return
	}
	if req.ModelA == "" || req.ModelB == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("models", "model_a and model_b are required"))
		return
	}

	test := abManager.Configure(req.ModelA, req.ModelB, req.SplitPct)
	httputil.WriteJSON(w, http.StatusOK, test)
}

// handleEliteABStatus returns A/B test status with win rates.
// GET /api/v1/elite/ab/status
func (svc *Service) handleEliteABStatus(w http.ResponseWriter, r *http.Request) {
	svc.mu.RLock()
	abManager := svc.abManager
	svc.mu.RUnlock()

	if abManager == nil {
		httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
			"enabled": false,
		})
		return
	}

	httputil.WriteJSON(w, http.StatusOK, abManager.Status())
}

// handleEliteABPromote promotes the winning model and ends the test.
// POST /api/v1/elite/ab/promote
func (svc *Service) handleEliteABPromote(w http.ResponseWriter, r *http.Request) {
	svc.mu.RLock()
	abManager := svc.abManager
	svc.mu.RUnlock()

	if abManager == nil {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("elite", "A/B testing is not available"))
		return
	}

	winner := abManager.Promote()
	if winner == "" {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("ab", "No active A/B test to promote"))
		return
	}

	httputil.WriteJSON(w, http.StatusOK, map[string]string{
		"winner": winner,
		"status": "promoted",
	})
}

// =============================================================================
// MULTI-MODE TRAINING HANDLERS
// =============================================================================

// handleStartSimPO starts a SimPO preference optimization training job.
// POST /api/v1/elite/training/simpo
// Body: TrainingConfig (optional -- uses defaults with LossType=simpo)
func (svc *Service) handleStartSimPO(w http.ResponseWriter, r *http.Request) {
	svc.startTrainingWithMode(w, r, training.LossSimPO)
}

// handleStartGRPO starts a GRPO reinforcement learning training job.
// POST /api/v1/elite/training/grpo
// Body: TrainingConfig (optional -- uses defaults with LossType=grpo)
func (svc *Service) handleStartGRPO(w http.ResponseWriter, r *http.Request) {
	svc.startTrainingWithMode(w, r, training.LossGRPO)
}

// startTrainingWithMode is the shared logic for mode-specific training endpoints.
func (svc *Service) startTrainingWithMode(w http.ResponseWriter, r *http.Request, mode training.LossType) {
	svc.mu.RLock()
	trainer := svc.trainer
	svc.mu.RUnlock()

	if trainer == nil {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("elite", "Trainer is not available"))
		return
	}

	config := training.DefaultTrainingConfig()
	config.LossType = mode

	// Allow partial override from request body
	if r.Body != nil && r.ContentLength > 0 {
		if err := json.NewDecoder(r.Body).Decode(&config); err != nil {
			httputil.WriteProblem(w, httputil.ProblemValidationInvalidBody(err))
			return
		}
		// Force the loss type to match the endpoint
		config.LossType = mode
	}

	job, err := trainer.StartJob(r.Context(), config)
	if err != nil {
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	httputil.WriteJSON(w, http.StatusAccepted, job)
}

// handleTrainingModes returns available training modes and their descriptions.
// GET /api/v1/elite/training/modes
func (svc *Service) handleTrainingModes(w http.ResponseWriter, _ *http.Request) {
	modes := []map[string]interface{}{
		{
			"id":          "sft",
			"name":        "Supervised Fine-Tuning",
			"description": "Standard instruction-tuning with LoRA. Best for initial training from feedback data.",
			"dataset":     "instruction/response pairs (OpenAI format)",
		},
		{
			"id":          "simpo",
			"name":        "SimPO (Simple Preference Optimization)",
			"description": "Preference-based alignment without a reference model. Requires chosen/rejected pairs.",
			"dataset":     "preference pairs (prompt + chosen + rejected)",
		},
		{
			"id":          "grpo",
			"name":        "GRPO (Group Relative Policy Optimization)",
			"description": "Reinforcement learning with group-based advantage estimation. Uses a reward function.",
			"dataset":     "prompts only (model generates completions)",
		},
		{
			"id":          "sapo",
			"name":        "SAPO (Self-play Alignment from Preference Optimization)",
			"description": "GRPO variant with self-play alignment. Uses loss_type='sapo' in GRPOTrainer.",
			"dataset":     "prompts only (model generates completions)",
		},
	}

	httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"modes":   modes,
		"default": "sft",
	})
}

// =============================================================================
// MODE ORCHESTRATION HANDLERS
// =============================================================================

// handleModeSwitch transitions between chat and train modes.
// POST /api/v1/elite/mode/switch
// Body: {"mode": "train"} or {"mode": "chat"}
func (svc *Service) handleModeSwitch(w http.ResponseWriter, r *http.Request) {
	svc.mu.RLock()
	orch := svc.orchestrator
	svc.mu.RUnlock()

	if orch == nil {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("elite", "Mode orchestrator is not available"))
		return
	}

	var req struct {
		Mode string `json:"mode"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidBody(err))
		return
	}

	target := modelpool.Mode(req.Mode)
	if target != modelpool.ModeChat && target != modelpool.ModeTrain {
		httputil.WriteProblem(w, httputil.ProblemValidationInvalidParameter("mode", "mode must be 'chat' or 'train'"))
		return
	}

	if err := orch.SwitchMode(r.Context(), target); err != nil {
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	httputil.WriteJSON(w, http.StatusOK, map[string]string{
		"mode":   string(orch.CurrentMode()),
		"status": "switched",
	})
}

// =============================================================================
// STUB HANDLERS (future features)
// =============================================================================

// handleRewardScores returns reward model scores (stub).
// GET /api/v1/elite/reward/scores
func (svc *Service) handleRewardScores(w http.ResponseWriter, _ *http.Request) {
	httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"available": false,
		"message":   "Reward model scoring not yet implemented. Requires hardware.",
		"scores":    []interface{}{},
	})
}

// handleRAGIngest triggers RAG document ingestion (stub).
// POST /api/v1/elite/rag/ingest
func (svc *Service) handleRAGIngest(w http.ResponseWriter, _ *http.Request) {
	httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"available": false,
		"message":   "RAG ingestion not yet implemented. Requires embedding model on hardware.",
	})
}
