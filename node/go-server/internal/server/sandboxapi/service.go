// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package sandboxapi provides the extracted Sandbox v1 HTTP service.
//
// Handlers were originally on the monolithic *Server struct in
// sandbox_handlers.go.  The sandboxManager and sandboxPool fields remain
// on *Server so that codegen_handler.go can still call s.getSandboxManager().
// This extracted service receives its own direct references via the
// constructor.
package sandboxapi

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jeranaias/mycelium/internal/httputil"
	"github.com/jeranaias/mycelium/internal/sandbox"
	"github.com/jeranaias/mycelium/internal/server"
)

// maxRequestBodySize is the IL5 security limit for request bodies (1 MiB).
const maxRequestBodySize = 1 << 20

// =============================================================================
// SERVICE
// =============================================================================

// Service provides Sandbox v1 HTTP handlers.
type Service struct {
	manager *sandbox.Manager
	pool    *sandbox.Pool
}

// NewService creates a new Sandbox v1 service.
func NewService(mgr *sandbox.Manager, pool *sandbox.Pool) *Service {
	return &Service{
		manager: mgr,
		pool:    pool,
	}
}

// RegisterRoutes registers all Sandbox v1 routes on the given mux.
func (svc *Service) RegisterRoutes(mux *http.ServeMux) {
	// T-15: Per-user rate limit for sandbox creation (5 per minute)
	sandboxLimiter := server.NewRateLimiter(5, time.Minute)
	mux.Handle("POST /v1/sandbox", server.RateLimitMiddleware(sandboxLimiter)(http.HandlerFunc(svc.handleCreateSandbox)))

	mux.HandleFunc("POST /v1/sandbox/{id}/exec", svc.handleSandboxExec)
	mux.HandleFunc("POST /v1/sandbox/{id}/exec/stream", svc.handleSandboxExecStream)
	mux.HandleFunc("POST /v1/sandbox/{id}/upload", svc.handleSandboxUpload)
	mux.HandleFunc("GET /v1/sandbox/{id}/files", svc.handleSandboxListFiles)
	mux.HandleFunc("GET /v1/sandbox/{id}/files/{name...}", svc.handleSandboxDownloadFile)
	mux.HandleFunc("DELETE /v1/sandbox/{id}", svc.handleDeleteSandbox)
}

// =============================================================================
// REQUEST / RESPONSE TYPES
// =============================================================================

// CreateSandboxRequest is the request body for POST /v1/sandbox.
type CreateSandboxRequest struct {
	ConversationID string `json:"conversation_id"`
	Classification string `json:"classification,omitempty"` // default: UNCLASSIFIED
	Image          string `json:"image,omitempty"`
	Memory         string `json:"memory,omitempty"`
	CPUs           string `json:"cpus,omitempty"`
	Timeout        int    `json:"timeout,omitempty"` // seconds
}

// CreateSandboxResponse is the response body for POST /v1/sandbox.
type CreateSandboxResponse struct {
	SandboxID      string `json:"sandbox_id"`
	ContainerID    string `json:"container_id"`
	Status         string `json:"status"`
	Classification string `json:"classification"`
	NetworkMode    string `json:"network_mode"`
}

// SandboxExecRequest is the request body for POST /v1/sandbox/{id}/exec.
type SandboxExecRequest struct {
	Code     string   `json:"code"`
	Language string   `json:"language"` // "python" or "javascript"
	Timeout  int      `json:"timeout"`  // seconds, max 300
	Files    []string `json:"files,omitempty"`
}

// SandboxExecResponse is the response body for POST /v1/sandbox/{id}/exec.
type SandboxExecResponse struct {
	ExitCode    int                 `json:"exit_code"`
	Stdout      string              `json:"stdout"`
	Stderr      string              `json:"stderr"`
	OutputFiles []sandbox.OutputFile `json:"output_files,omitempty"`
	DurationMs  int64               `json:"duration_ms"`
	Truncated   bool                `json:"truncated"`
}

// =============================================================================
// HELPERS
// =============================================================================

// getUserID extracts the current user ID from the request.
//
// SECURITY: Reads user ID from the authenticated JWT subject claim in the
// request context. Falls back to X-User-ID header only when BOTH
// RIGRUN_DEV_MODE and RIGRUN_ALLOW_HEADER_AUTH are set.
// Returns "" when no identity is available (unauthenticated).
func getUserID(r *http.Request) string {
	if claims := httputil.ClaimsFromContext(r.Context()); claims != nil && claims.Subject != "" {
		return claims.Subject
	}
	// T-10: Header-based identity requires BOTH dev mode AND explicit allow flag.
	if os.Getenv("RIGRUN_DEV_MODE") == "true" && os.Getenv("RIGRUN_ALLOW_HEADER_AUTH") == "true" {
		if hdr := r.Header.Get("X-User-ID"); hdr != "" {
			log.Printf("SECURITY_WARNING | user_id from header (dev mode + header auth enabled) path=%s", r.URL.Path)
			return hdr
		}
	}
	return ""
}

// checkSandboxOwnership verifies the requesting user owns the sandbox.
// Returns true if access is allowed, or writes a 403 and returns false.
func (svc *Service) checkSandboxOwnership(w http.ResponseWriter, r *http.Request, sb *sandbox.Sandbox) bool {
	userID := getUserID(r)
	if userID == "" {
		// No authenticated user — allow (auth middleware handles access control)
		return true
	}
	if sb.CreatedBy == "" {
		// Legacy sandbox without ownership info — allow
		return true
	}
	if sb.CreatedBy != userID {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:   "urn:rigrun:error:authorization:forbidden",
			Title:  "Forbidden",
			Status: http.StatusForbidden,
			Detail: "You do not have permission to access this sandbox.",
		})
		return false
	}
	return true
}

// truncateContainerID returns first 12 chars of a container ID.
func truncateContainerID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

// emitSSEEvent sends a named SSE event for sandbox execution progress.
func emitSSEEvent(w http.ResponseWriter, flusher http.Flusher, eventName string, data map[string]interface{}) error {
	jsonData, err := json.Marshal(data)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventName, jsonData); err != nil {
		return err
	}
	flusher.Flush()
	return nil
}

// =============================================================================
// POST /v1/sandbox — Create sandbox
// =============================================================================

func (svc *Service) handleCreateSandbox(w http.ResponseWriter, r *http.Request) {
	mgr := svc.manager
	if mgr == nil {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:   "urn:rigrun:error:sandbox:unavailable",
			Title:  "Sandbox Unavailable",
			Status: http.StatusServiceUnavailable,
			Detail: "Docker sandbox is not available. Code execution will use host-based fallback.",
		})
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodySize)

	var req CreateSandboxRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:   "about:blank",
			Title:  "Invalid Request",
			Status: http.StatusBadRequest,
			Detail: "Request body must be valid JSON: " + err.Error(),
		})
		return
	}

	if req.ConversationID == "" {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:   "about:blank",
			Title:  "Invalid Request",
			Status: http.StatusBadRequest,
			Detail: "conversation_id is required",
		})
		return
	}

	classification := req.Classification
	if classification == "" {
		classification = "UNCLASSIFIED"
	}

	// T-14: Validate sandbox request parameters
	allowedImages := map[string]bool{
		"":                              true, // default
		"python:3.12-slim":              true,
		"python:3.11-slim":              true,
		"node:20-slim":                  true,
		"node:22-slim":                  true,
		"rigrun/sandbox-python:latest":  true,
		"rigrun/sandbox-node:latest":    true,
	}
	if req.Image != "" && !allowedImages[req.Image] {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:   "about:blank",
			Title:  "Invalid Request",
			Status: http.StatusBadRequest,
			Detail: fmt.Sprintf("image %q is not in the allowed image list", req.Image),
		})
		return
	}

	// Validate memory cap (max 2GB)
	if req.Memory != "" {
		mem := req.Memory
		if strings.HasSuffix(mem, "g") || strings.HasSuffix(mem, "G") {
			// e.g. "2g" or "2G" — check numeric value
			numStr := strings.TrimRight(mem, "gGmMbB")
			if num, err := strconv.Atoi(numStr); err != nil || num > 2 {
				httputil.WriteProblem(w, &httputil.ProblemDetails{
					Type:   "about:blank",
					Title:  "Invalid Request",
					Status: http.StatusBadRequest,
					Detail: "memory must not exceed 2g",
				})
				return
			}
		}
	}

	// Validate CPUs cap (max 4)
	if req.CPUs != "" {
		if cpuVal, err := strconv.ParseFloat(req.CPUs, 64); err != nil || cpuVal > 4.0 || cpuVal <= 0 {
			httputil.WriteProblem(w, &httputil.ProblemDetails{
				Type:   "about:blank",
				Title:  "Invalid Request",
				Status: http.StatusBadRequest,
				Detail: "cpus must be between 0 and 4",
			})
			return
		}
	}

	// Validate timeout cap (max 600 seconds / 10 minutes)
	if req.Timeout > 600 {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:   "about:blank",
			Title:  "Invalid Request",
			Status: http.StatusBadRequest,
			Detail: "timeout must not exceed 600 seconds",
		})
		return
	}

	// Build config from request (with defaults)
	config := sandbox.DefaultSandboxConfig()
	if req.Image != "" {
		config.Image = req.Image
	}
	if req.Memory != "" {
		config.Memory = req.Memory
	}
	if req.CPUs != "" {
		config.CPUs = req.CPUs
	}
	if req.Timeout > 0 {
		config.Timeout = time.Duration(req.Timeout) * time.Second
	}

	// Use pool if available, otherwise direct creation
	var sb *sandbox.Sandbox
	var err error

	if svc.pool != nil {
		sb, err = svc.pool.Acquire(req.ConversationID, classification)
	} else {
		sb, err = mgr.CreateSandbox(req.ConversationID, classification, config)
	}

	// Set ownership to requesting user
	if sb != nil {
		userID := getUserID(r)
		if userID != "" {
			sb.CreatedBy = userID
		}
	}

	if err != nil {
		log.Printf("SANDBOX_CREATE_ERROR | conversation=%s error=%v", req.ConversationID, err)
		status := http.StatusInternalServerError
		if strings.Contains(err.Error(), "classification") || strings.Contains(err.Error(), "not permitted") {
			status = http.StatusForbidden
		} else if strings.Contains(err.Error(), "limit reached") {
			status = http.StatusTooManyRequests
		}
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:   "urn:rigrun:error:sandbox:create_failed",
			Title:  "Sandbox Creation Failed",
			Status: status,
			Detail: err.Error(),
		})
		return
	}

	log.Printf("AUDIT | action=sandbox.create user=%s sandbox_id=%s conversation=%s classification=%s",
		getUserID(r), sb.ID, req.ConversationID, sb.Classification)

	httputil.WriteJSON(w, http.StatusCreated, CreateSandboxResponse{
		SandboxID:      sb.ID,
		ContainerID:    truncateContainerID(sb.ContainerID),
		Status:         sb.Status,
		Classification: sb.Classification,
		NetworkMode:    sb.Config.NetworkMode,
	})
}

// =============================================================================
// POST /v1/sandbox/{id}/exec — Execute code
// =============================================================================

func (svc *Service) handleSandboxExec(w http.ResponseWriter, r *http.Request) {
	mgr := svc.manager
	if mgr == nil {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:   "urn:rigrun:error:sandbox:unavailable",
			Title:  "Sandbox Unavailable",
			Status: http.StatusServiceUnavailable,
			Detail: "Docker sandbox is not available.",
		})
		return
	}

	sandboxID := r.PathValue("id")
	if sandboxID == "" {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:   "about:blank",
			Title:  "Invalid Request",
			Status: http.StatusBadRequest,
			Detail: "sandbox ID is required",
		})
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodySize)

	var req SandboxExecRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:   "about:blank",
			Title:  "Invalid Request",
			Status: http.StatusBadRequest,
			Detail: "Request body must be valid JSON: " + err.Error(),
		})
		return
	}

	if req.Code == "" {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:   "about:blank",
			Title:  "Invalid Request",
			Status: http.StatusBadRequest,
			Detail: "code is required",
		})
		return
	}

	if req.Language == "" {
		req.Language = "python"
	}

	// Enforce timeout limits
	if req.Timeout <= 0 {
		req.Timeout = 60
	}
	if req.Timeout > 300 {
		req.Timeout = 300
	}

	// Look up the sandbox to get its classification for validation
	sb, err := mgr.GetSandbox(sandboxID)
	if err != nil {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:   "urn:rigrun:error:sandbox:not_found",
			Title:  "Sandbox Not Found",
			Status: http.StatusNotFound,
			Detail: err.Error(),
		})
		return
	}

	// Ownership check
	if !svc.checkSandboxOwnership(w, r, sb) {
		return
	}

	// Validate code before execution
	if err := sandbox.ValidateCode(req.Code, req.Language, sb.Classification); err != nil {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:   "urn:rigrun:error:sandbox:validation_failed",
			Title:  "Code Validation Failed",
			Status: http.StatusBadRequest,
			Detail: err.Error(),
		})
		return
	}

	// Execute code
	execReq := sandbox.ExecRequest{
		Code:     req.Code,
		Language: req.Language,
		Timeout:  req.Timeout,
		Files:    req.Files,
	}

	log.Printf("AUDIT | action=sandbox.exec user=%s sandbox_id=%s language=%s", getUserID(r), sandboxID, req.Language)

	result, err := mgr.ExecuteCode(sandboxID, execReq)
	if err != nil {
		log.Printf("SANDBOX_EXEC_ERROR | id=%s error=%v", sandboxID, err)
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:   "urn:rigrun:error:sandbox:exec_failed",
			Title:  "Execution Failed",
			Status: http.StatusInternalServerError,
			Detail: err.Error(),
		})
		return
	}

	httputil.WriteJSON(w, http.StatusOK, SandboxExecResponse{
		ExitCode:    result.ExitCode,
		Stdout:      result.Stdout,
		Stderr:      result.Stderr,
		OutputFiles: result.OutputFiles,
		DurationMs:  result.Duration.Milliseconds(),
		Truncated:   result.Truncated,
	})
}

// =============================================================================
// POST /v1/sandbox/{id}/exec/stream — Execute code (SSE streaming)
// =============================================================================

func (svc *Service) handleSandboxExecStream(w http.ResponseWriter, r *http.Request) {
	mgr := svc.manager
	if mgr == nil {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:   "urn:rigrun:error:sandbox:unavailable",
			Title:  "Sandbox Unavailable",
			Status: http.StatusServiceUnavailable,
			Detail: "Docker sandbox is not available.",
		})
		return
	}

	sandboxID := r.PathValue("id")
	if sandboxID == "" {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:   "about:blank",
			Title:  "Invalid Request",
			Status: http.StatusBadRequest,
			Detail: "sandbox ID is required",
		})
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodySize)

	var req SandboxExecRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:   "about:blank",
			Title:  "Invalid Request",
			Status: http.StatusBadRequest,
			Detail: "Request body must be valid JSON: " + err.Error(),
		})
		return
	}

	if req.Code == "" {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:   "about:blank",
			Title:  "Invalid Request",
			Status: http.StatusBadRequest,
			Detail: "code is required",
		})
		return
	}

	if req.Language == "" {
		req.Language = "python"
	}
	if req.Timeout <= 0 {
		req.Timeout = 60
	}
	if req.Timeout > 300 {
		req.Timeout = 300
	}

	// Validate sandbox exists and get classification
	sb, err := mgr.GetSandbox(sandboxID)
	if err != nil {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:   "urn:rigrun:error:sandbox:not_found",
			Title:  "Sandbox Not Found",
			Status: http.StatusNotFound,
			Detail: err.Error(),
		})
		return
	}

	// Ownership check
	if !svc.checkSandboxOwnership(w, r, sb) {
		return
	}

	// Validate code
	if err := sandbox.ValidateCode(req.Code, req.Language, sb.Classification); err != nil {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:   "urn:rigrun:error:sandbox:validation_failed",
			Title:  "Code Validation Failed",
			Status: http.StatusBadRequest,
			Detail: err.Error(),
		})
		return
	}

	// Set up SSE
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

	start := time.Now()

	// Emit sandbox_start event
	_ = emitSSEEvent(w, flusher, "sandbox_start", map[string]interface{}{
		"sandbox_id": sandboxID,
		"language":   req.Language,
	})

	// Execute with streaming callback
	execReq := sandbox.ExecRequest{
		Code:     req.Code,
		Language: req.Language,
		Timeout:  req.Timeout,
		Files:    req.Files,
	}

	execErr := mgr.ExecuteCodeStream(sandboxID, execReq, func(stream, data string) {
		eventName := "sandbox_stdout"
		if stream == "stderr" {
			eventName = "sandbox_stderr"
		}
		_ = emitSSEEvent(w, flusher, eventName, map[string]interface{}{
			"sandbox_id": sandboxID,
			"data":       data,
		})
	})

	duration := time.Since(start)

	if execErr != nil {
		_ = emitSSEEvent(w, flusher, "sandbox_error", map[string]interface{}{
			"sandbox_id": sandboxID,
			"error":      execErr.Error(),
		})
	}

	// List output files and emit events for each
	outputFiles, err := mgr.ListOutputFiles(sandboxID)
	if err == nil {
		for _, f := range outputFiles {
			_ = emitSSEEvent(w, flusher, "sandbox_output", map[string]interface{}{
				"sandbox_id": sandboxID,
				"file":       f,
			})
		}
	}

	// Emit completion
	exitCode := 0
	if execErr != nil {
		exitCode = 1
	}
	_ = emitSSEEvent(w, flusher, "sandbox_complete", map[string]interface{}{
		"sandbox_id": sandboxID,
		"exit_code":  exitCode,
		"duration":   duration.Milliseconds(),
	})
}

// =============================================================================
// POST /v1/sandbox/{id}/upload — Upload file
// =============================================================================

func (svc *Service) handleSandboxUpload(w http.ResponseWriter, r *http.Request) {
	mgr := svc.manager
	if mgr == nil {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:   "urn:rigrun:error:sandbox:unavailable",
			Title:  "Sandbox Unavailable",
			Status: http.StatusServiceUnavailable,
			Detail: "Docker sandbox is not available.",
		})
		return
	}

	sandboxID := r.PathValue("id")
	if sandboxID == "" {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:   "about:blank",
			Title:  "Invalid Request",
			Status: http.StatusBadRequest,
			Detail: "sandbox ID is required",
		})
		return
	}

	// Parse multipart form (max 50MB)
	if err := r.ParseMultipartForm(50 * 1024 * 1024); err != nil {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:   "about:blank",
			Title:  "Invalid Request",
			Status: http.StatusBadRequest,
			Detail: "Failed to parse multipart form: " + err.Error(),
		})
		return
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:   "about:blank",
			Title:  "Invalid Request",
			Status: http.StatusBadRequest,
			Detail: "file field is required: " + err.Error(),
		})
		return
	}
	defer file.Close()

	// NOTE: This reads the entire file into memory (up to 50 MB). An
	// io.LimitReader caps the maximum allocation to prevent OOM from oversized
	// uploads, but for large files memory pressure is still significant.
	// TODO(perf): Stream the file directly to the sandbox filesystem via
	// io.Copy instead of buffering the full contents. Deferred because the
	// current UploadFile API accepts []byte; changing it to accept an
	// io.Reader requires coordinating with the sandbox manager interface.
	content, err := io.ReadAll(io.LimitReader(file, 50*1024*1024)) // 50MB limit matching multipart limit
	if err != nil {
		httputil.WriteProblem(w, httputil.ProblemServerInternal(err))
		return
	}

	// Sanitize filename to prevent path traversal via crafted filenames.
	safeFilename := filepath.Base(header.Filename)

	if err := mgr.UploadFile(sandboxID, safeFilename, content); err != nil {
		log.Printf("SANDBOX_UPLOAD_ERROR | id=%s filename=%s error=%v", sandboxID, safeFilename, err)
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:   "urn:rigrun:error:sandbox:upload_failed",
			Title:  "Upload Failed",
			Status: http.StatusInternalServerError,
			Detail: err.Error(),
		})
		return
	}

	httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"sandbox_id": sandboxID,
		"filename":   safeFilename,
		"size_bytes": len(content),
		"uploaded":   true,
	})
}

// =============================================================================
// GET /v1/sandbox/{id}/files — List output files
// =============================================================================

func (svc *Service) handleSandboxListFiles(w http.ResponseWriter, r *http.Request) {
	mgr := svc.manager
	if mgr == nil {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:   "urn:rigrun:error:sandbox:unavailable",
			Title:  "Sandbox Unavailable",
			Status: http.StatusServiceUnavailable,
			Detail: "Docker sandbox is not available.",
		})
		return
	}

	sandboxID := r.PathValue("id")
	if sandboxID == "" {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:   "about:blank",
			Title:  "Invalid Request",
			Status: http.StatusBadRequest,
			Detail: "sandbox ID is required",
		})
		return
	}

	files, err := mgr.ListOutputFiles(sandboxID)
	if err != nil {
		status := http.StatusInternalServerError
		if strings.Contains(err.Error(), "not found") {
			status = http.StatusNotFound
		}
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:   "urn:rigrun:error:sandbox:list_files_failed",
			Title:  "List Files Failed",
			Status: status,
			Detail: err.Error(),
		})
		return
	}

	httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"sandbox_id": sandboxID,
		"files":      files,
	})
}

// =============================================================================
// GET /v1/sandbox/{id}/files/{name...} — Download output file
// =============================================================================

func (svc *Service) handleSandboxDownloadFile(w http.ResponseWriter, r *http.Request) {
	mgr := svc.manager
	if mgr == nil {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:   "urn:rigrun:error:sandbox:unavailable",
			Title:  "Sandbox Unavailable",
			Status: http.StatusServiceUnavailable,
			Detail: "Docker sandbox is not available.",
		})
		return
	}

	sandboxID := r.PathValue("id")
	fileName := r.PathValue("name")
	if sandboxID == "" || fileName == "" {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:   "about:blank",
			Title:  "Invalid Request",
			Status: http.StatusBadRequest,
			Detail: "sandbox ID and file name are required",
		})
		return
	}

	// Get sandbox to determine workspace path
	sb, err := mgr.GetSandbox(sandboxID)
	if err != nil {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:   "urn:rigrun:error:sandbox:not_found",
			Title:  "Sandbox Not Found",
			Status: http.StatusNotFound,
			Detail: err.Error(),
		})
		return
	}

	// Construct the file path (prevent path traversal)
	if strings.Contains(fileName, "..") || strings.Contains(fileName, "/") || strings.Contains(fileName, "\\") {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:   "about:blank",
			Title:  "Invalid Request",
			Status: http.StatusBadRequest,
			Detail: "file name must not contain path separators or '..'",
		})
		return
	}

	filePath := sb.Config.WorkDir + "/" + fileName

	content, err := mgr.DownloadFile(sandboxID, filePath)
	if err != nil {
		log.Printf("SANDBOX_DOWNLOAD_ERROR | id=%s file=%s error=%v", sandboxID, fileName, err)
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:   "urn:rigrun:error:sandbox:download_failed",
			Title:  "Download Failed",
			Status: http.StatusInternalServerError,
			Detail: err.Error(),
		})
		return
	}

	// Set content type and disposition
	mimeType := sandbox.GuessMIMEType(fileName)
	w.Header().Set("Content-Type", mimeType)
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", fileName))
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(content)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(content)
}

// =============================================================================
// DELETE /v1/sandbox/{id} — Delete sandbox
// =============================================================================

func (svc *Service) handleDeleteSandbox(w http.ResponseWriter, r *http.Request) {
	mgr := svc.manager
	if mgr == nil {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:   "urn:rigrun:error:sandbox:unavailable",
			Title:  "Sandbox Unavailable",
			Status: http.StatusServiceUnavailable,
			Detail: "Docker sandbox is not available.",
		})
		return
	}

	sandboxID := r.PathValue("id")
	if sandboxID == "" {
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:   "about:blank",
			Title:  "Invalid Request",
			Status: http.StatusBadRequest,
			Detail: "sandbox ID is required",
		})
		return
	}

	// Ownership check: look up sandbox before deleting
	if sb, err := mgr.GetSandbox(sandboxID); err == nil {
		if !svc.checkSandboxOwnership(w, r, sb) {
			return
		}
	}

	if err := mgr.StopSandbox(sandboxID); err != nil {
		status := http.StatusInternalServerError
		if strings.Contains(err.Error(), "not found") {
			status = http.StatusNotFound
		}
		httputil.WriteProblem(w, &httputil.ProblemDetails{
			Type:   "urn:rigrun:error:sandbox:delete_failed",
			Title:  "Delete Failed",
			Status: status,
			Detail: err.Error(),
		})
		return
	}

	log.Printf("AUDIT | action=sandbox.delete user=%s sandbox_id=%s", getUserID(r), sandboxID)

	httputil.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"sandbox_id": sandboxID,
		"deleted":    true,
	})
}
