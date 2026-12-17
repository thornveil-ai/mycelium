// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/jeranaias/mycelium/internal/files"
	"github.com/jeranaias/mycelium/internal/sandbox"
	"github.com/jeranaias/mycelium/internal/tools"
)

// =============================================================================
// CODEGEN HANDLER
//
// POST /v1/codegen/execute
//
// Accepts Python code, executes it via CodeInterpreterExecutor, stores any
// generated files in the file system, and returns file metadata.
// =============================================================================

// CodegenRequest is the request body for code execution.
type CodegenRequest struct {
	Code    string `json:"code"`
	Timeout int    `json:"timeout,omitempty"` // seconds, default 60
}

// CodegenResponse is the response body for code execution.
type CodegenResponse struct {
	Success bool                 `json:"success"`
	Files   []CodegenFileResult  `json:"files"`
	Stdout  string               `json:"stdout,omitempty"`
	Stderr  string               `json:"stderr,omitempty"`
	Error   string               `json:"error,omitempty"`
	Duration string              `json:"duration"`
}

// CodegenFileResult describes a generated file that has been stored.
type CodegenFileResult struct {
	FileID   string `json:"file_id"`
	Filename string `json:"filename"`
	MimeType string `json:"mime_type"`
	Size     int64  `json:"size_bytes"`
	URL      string `json:"url"`
}

// handleCodegenExecute handles POST /v1/codegen/execute
func (s *Server) handleCodegenExecute(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	// Limit request body size to prevent DoS.
	r.Body = http.MaxBytesReader(w, r.Body, MaxRequestBodySize)

	// Parse request
	var req CodegenRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Invalid Request",
			Status:   http.StatusBadRequest,
			Detail:   "Request body must be valid JSON: " + err.Error(),
			Instance: r.URL.Path,
		})
		return
	}

	if req.Code == "" {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Invalid Request",
			Status:   http.StatusBadRequest,
			Detail:   "code field is required",
			Instance: r.URL.Path,
		})
		return
	}

	// Default timeout
	if req.Timeout <= 0 {
		req.Timeout = 60
	}
	if req.Timeout > 300 {
		req.Timeout = 300
	}

	log.Printf("CODEGEN_START | code_len=%d timeout=%ds", len(req.Code), req.Timeout)

	// Determine classification from request context (default: UNCLASSIFIED)
	classification := r.Header.Get("X-Classification")
	if classification == "" {
		classification = "UNCLASSIFIED"
	}

	// Try Docker sandbox first, fall back to host-based execution
	mgr := s.getSandboxManager()
	if mgr != nil && mgr.IsAvailable() {
		s.executeCodegenViaSandbox(ctx, w, r, req, classification)
		return
	}

	// Fallback: host-based CodeInterpreterExecutor
	log.Printf("CODEGEN_FALLBACK | reason=docker_unavailable using=host_executor")
	s.executeCodegenViaHost(ctx, w, r, req)
}

// executeCodegenViaSandbox runs codegen through Docker sandbox (preferred path).
func (s *Server) executeCodegenViaSandbox(ctx context.Context, w http.ResponseWriter, r *http.Request, req CodegenRequest, classification string) {
	mgr := s.getSandboxManager()

	// Validate code before execution
	if err := sandbox.ValidateCode(req.Code, "python", classification); err != nil {
		s.writeJSON(w, http.StatusOK, CodegenResponse{
			Success:  false,
			Error:    fmt.Sprintf("code validation failed: %s", err.Error()),
			Duration: "0s",
		})
		return
	}

	// Get or create a sandbox (use conversation ID from header if available)
	conversationID := r.Header.Get("X-Conversation-ID")
	if conversationID == "" {
		conversationID = fmt.Sprintf("codegen_%d", time.Now().UnixMilli())
	}

	var sb *sandbox.Sandbox
	var err error

	pool := s.getSandboxPool()
	if pool != nil {
		sb, err = pool.Acquire(conversationID, classification)
	} else {
		config := sandbox.DefaultSandboxConfig()
		sb, err = mgr.CreateSandbox(conversationID, classification, config)
	}

	if err != nil {
		log.Printf("CODEGEN_SANDBOX_ERROR | error=%v (falling back to host)", err)
		s.executeCodegenViaHost(ctx, w, r, req)
		return
	}

	start := time.Now()

	execReq := sandbox.ExecRequest{
		Code:     req.Code,
		Language: "python",
		Timeout:  req.Timeout,
	}

	result, err := mgr.ExecuteCode(sb.ID, execReq)
	if err != nil {
		log.Printf("CODEGEN_SANDBOX_EXEC_ERROR | sandbox=%s error=%v", sb.ID, err)
		s.writeJSON(w, http.StatusInternalServerError, CodegenResponse{
			Success:  false,
			Error:    err.Error(),
			Duration: time.Since(start).String(),
		})
		return
	}

	if result.ExitCode != 0 && len(result.OutputFiles) == 0 {
		log.Printf("CODEGEN_SANDBOX_FAIL | sandbox=%s exit=%d", sb.ID, result.ExitCode)
		s.writeJSON(w, http.StatusOK, CodegenResponse{
			Success:  false,
			Stdout:   result.Stdout,
			Stderr:   result.Stderr,
			Error:    fmt.Sprintf("execution failed with exit code %d", result.ExitCode),
			Duration: result.Duration.String(),
		})
		return
	}

	// Download output files from sandbox and store them
	fileStore := s.getFileStore(w)
	if fileStore == nil {
		return
	}

	userID := getUserID(r)
	storedFiles := make([]CodegenFileResult, 0, len(result.OutputFiles))

	for _, outFile := range result.OutputFiles {
		content, dlErr := mgr.DownloadFile(sb.ID, outFile.Path)
		if dlErr != nil {
			log.Printf("CODEGEN_SANDBOX_DL_ERROR | file=%s error=%v", outFile.Name, dlErr)
			continue
		}

		stored, storeErr := s.storeSandboxFile(ctx, fileStore, userID, outFile.Name, outFile.MIMEType, content)
		if storeErr != nil {
			log.Printf("CODEGEN_SANDBOX_STORE_ERROR | file=%s error=%v", outFile.Name, storeErr)
			continue
		}

		storedFiles = append(storedFiles, *stored)
		log.Printf("CODEGEN_SANDBOX_FILE | file_id=%s filename=%s size=%d", stored.FileID, stored.Filename, stored.Size)
	}

	log.Printf("CODEGEN_SANDBOX_COMPLETE | sandbox=%s files=%d duration=%v", sb.ID, len(storedFiles), result.Duration)

	s.writeJSON(w, http.StatusOK, CodegenResponse{
		Success:  true,
		Files:    storedFiles,
		Stdout:   result.Stdout,
		Stderr:   result.Stderr,
		Duration: result.Duration.String(),
	})
}

// executeCodegenViaHost runs codegen through the host-based CodeInterpreterExecutor (fallback).
func (s *Server) executeCodegenViaHost(ctx context.Context, w http.ResponseWriter, r *http.Request, req CodegenRequest) {
	// Execute via CodeInterpreterExecutor
	executor := &tools.CodeInterpreterExecutor{}
	params := map[string]interface{}{
		"code":    req.Code,
		"timeout": req.Timeout,
	}

	result, err := executor.Execute(ctx, params)
	// Always clean up temp directory after we're done copying files
	if result.TempDir != "" {
		defer os.RemoveAll(result.TempDir)
	}
	if err != nil {
		log.Printf("CODEGEN_ERROR | error=%v", err)
		s.writeJSON(w, http.StatusInternalServerError, CodegenResponse{
			Success:  false,
			Error:    err.Error(),
			Duration: result.Duration.String(),
		})
		return
	}

	if !result.Success {
		log.Printf("CODEGEN_FAIL | error=%s duration=%v", result.Error, result.Duration)
		s.writeJSON(w, http.StatusOK, CodegenResponse{
			Success:  false,
			Error:    result.Error,
			Duration: result.Duration.String(),
		})
		return
	}

	// Parse the executor result to get generated files
	var execResult struct {
		Files  []tools.GeneratedFile `json:"files"`
		Stdout string                `json:"stdout"`
		Stderr string                `json:"stderr"`
	}
	if err := json.Unmarshal([]byte(result.Output), &execResult); err != nil {
		log.Printf("CODEGEN_PARSE_ERROR | error=%v", err)
		s.writeJSON(w, http.StatusOK, CodegenResponse{
			Success:  true,
			Stdout:   result.Output,
			Duration: result.Duration.String(),
		})
		return
	}

	// Store each generated file via FileMetadataStore
	fileStore := s.getFileStore(w)
	if fileStore == nil {
		return // Error already written by getFileStore
	}

	userID := getUserID(r)
	storedFiles := make([]CodegenFileResult, 0, len(execResult.Files))

	for _, genFile := range execResult.Files {
		stored, err := s.storeGeneratedFile(ctx, fileStore, userID, genFile)
		if err != nil {
			log.Printf("CODEGEN_STORE_ERROR | file=%s error=%v", genFile.Filename, err)
			continue // Skip files that fail to store
		}
		storedFiles = append(storedFiles, *stored)
		log.Printf("CODEGEN_FILE_STORED | file_id=%s filename=%s size=%d", stored.FileID, stored.Filename, stored.Size)
	}

	log.Printf("CODEGEN_COMPLETE | files=%d duration=%v", len(storedFiles), result.Duration)

	s.writeJSON(w, http.StatusOK, CodegenResponse{
		Success:  true,
		Files:    storedFiles,
		Stdout:   execResult.Stdout,
		Stderr:   execResult.Stderr,
		Duration: result.Duration.String(),
	})
}

// storeGeneratedFile copies a generated file to permanent storage.
func (s *Server) storeGeneratedFile(
	_ context.Context,
	store *files.FileMetadataStore,
	userID string,
	genFile tools.GeneratedFile,
) (*CodegenFileResult, error) {
	// Generate a unique file ID
	fileID := files.GenerateFileID()

	// Determine storage path
	ext := filepath.Ext(genFile.Filename)
	storageName := fileID + ext

	s.mu.RLock()
	storagePath := s.fileStoragePath
	s.mu.RUnlock()

	userDir := filepath.Join(storagePath, userID)
	if err := os.MkdirAll(userDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create user dir: %w", err)
	}

	destPath := filepath.Join(userDir, storageName)

	// Copy file from temp to permanent storage.
	// Explicitly close and sync to ensure data is flushed and errors are caught.
	srcFile, err := os.Open(genFile.TempPath)
	if err != nil {
		return nil, fmt.Errorf("failed to open source: %w", err)
	}
	defer srcFile.Close()

	dstFile, err := os.Create(destPath)
	if err != nil {
		return nil, fmt.Errorf("failed to create dest: %w", err)
	}
	// Ensure file descriptor is closed on all paths (including panics).
	// Explicit Close() below runs first; this defer becomes a safe no-op.
	defer dstFile.Close()

	written, err := io.Copy(dstFile, srcFile)
	if err != nil {
		if rmErr := os.Remove(destPath); rmErr != nil {
			log.Printf("DEBUG: cleanup failed: %v", rmErr)
		}
		return nil, fmt.Errorf("failed to copy file: %w", err)
	}

	// Sync to ensure data reaches disk before we report success.
	if err := dstFile.Sync(); err != nil {
		if rmErr := os.Remove(destPath); rmErr != nil {
			log.Printf("DEBUG: cleanup failed: %v", rmErr)
		}
		return nil, fmt.Errorf("failed to sync file: %w", err)
	}

	if err := dstFile.Close(); err != nil {
		if rmErr := os.Remove(destPath); rmErr != nil {
			log.Printf("DEBUG: cleanup failed: %v", rmErr)
		}
		return nil, fmt.Errorf("failed to close dest file: %w", err)
	}

	// Save metadata
	meta := &files.FileMetadata{
		ID:               fileID,
		Filename:         genFile.Filename,
		OriginalFilename: genFile.Filename,
		MimeType:         genFile.MimeType,
		SizeBytes:        written,
		OriginalSize:     genFile.SizeBytes,
		Purpose:          "codegen_output",
		URL:              fmt.Sprintf("/v1/files/%s", fileID),
		UserID:           userID,
		CreatedAt:        time.Now(),
		Status:           files.FileStatusReady,
	}

	if err := store.Save(meta); err != nil {
		if rmErr := os.Remove(destPath); rmErr != nil {
			log.Printf("DEBUG: cleanup failed: %v", rmErr)
		}
		return nil, fmt.Errorf("failed to save metadata: %w", err)
	}

	return &CodegenFileResult{
		FileID:   fileID,
		Filename: genFile.Filename,
		MimeType: genFile.MimeType,
		Size:     written,
		URL:      meta.URL,
	}, nil
}

// storeSandboxFile stores a file downloaded from a sandbox container into
// permanent file storage. This is the sandbox equivalent of storeGeneratedFile.
func (s *Server) storeSandboxFile(
	_ context.Context,
	store *files.FileMetadataStore,
	userID string,
	filename string,
	mimeType string,
	content []byte,
) (*CodegenFileResult, error) {
	fileID := files.GenerateFileID()

	ext := filepath.Ext(filename)
	storageName := fileID + ext

	s.mu.RLock()
	storagePath := s.fileStoragePath
	s.mu.RUnlock()

	userDir := filepath.Join(storagePath, userID)
	if err := os.MkdirAll(userDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create user dir: %w", err)
	}

	destPath := filepath.Join(userDir, storageName)

	if err := os.WriteFile(destPath, content, 0644); err != nil {
		return nil, fmt.Errorf("failed to write file: %w", err)
	}

	meta := &files.FileMetadata{
		ID:               fileID,
		Filename:         filename,
		OriginalFilename: filename,
		MimeType:         mimeType,
		SizeBytes:        int64(len(content)),
		OriginalSize:     int64(len(content)),
		Purpose:          "sandbox_output",
		URL:              fmt.Sprintf("/v1/files/%s", fileID),
		UserID:           userID,
		CreatedAt:        time.Now(),
		Status:           files.FileStatusReady,
	}

	if err := store.Save(meta); err != nil {
		if rmErr := os.Remove(destPath); rmErr != nil {
			log.Printf("DEBUG: cleanup failed: %v", rmErr)
		}
		return nil, fmt.Errorf("failed to save metadata: %w", err)
	}

	return &CodegenFileResult{
		FileID:   fileID,
		Filename: filename,
		MimeType: mimeType,
		Size:     int64(len(content)),
		URL:      meta.URL,
	}, nil
}

// =============================================================================
// STREAMING INTEGRATION: Auto-detect and execute code blocks in LLM output
// =============================================================================

// codegenBlockRegex matches <codegen>...</codegen> tags in LLM output.
// The LLM is instructed to wrap executable code in these tags.
var codegenBlockRegex = regexp.MustCompile(`(?s)<codegen>(.*?)</codegen>`)

// pythonCodeBlockRegex matches ```python ... ``` blocks as a fallback.
// Uses multiline mode (^/$ match line boundaries) so mid-line backticks
// (e.g. "use the ```python` tag") are not mistaken for code fences.
var pythonCodeBlockRegex = regexp.MustCompile("(?ms)^```python\\s*\\n(.*?)\\n```")

// processCodegenBlocks scans the completed LLM response for code blocks,
// executes them, stores output files, and emits SSE events for the frontend.
func (s *Server) processCodegenBlocks(ctx context.Context, w http.ResponseWriter, flusher http.Flusher, content string, r *http.Request) {
	// Look for explicit <codegen> tags first, then fallback to ```python blocks
	var codeBlocks []string

	if matches := codegenBlockRegex.FindAllStringSubmatch(content, -1); len(matches) > 0 {
		for _, m := range matches {
			code := strings.TrimSpace(m[1])
			// Strip markdown code fences that the LLM may have included
			// inside the <codegen> tags (e.g. ```python\n...\n```)
			code = stripMarkdownFences(code)
			if code != "" {
				codeBlocks = append(codeBlocks, code)
			}
		}
	}

	// If no <codegen> tags, check for ```python blocks that contain file-generation patterns
	if len(codeBlocks) == 0 {
		if matches := pythonCodeBlockRegex.FindAllStringSubmatch(content, -1); len(matches) > 0 {
			for _, m := range matches {
				code := strings.TrimSpace(m[1])
				if code != "" && looksLikeDocGenCode(code) {
					codeBlocks = append(codeBlocks, code)
				}
			}
		}
	}

	if len(codeBlocks) == 0 {
		return // No code to execute
	}

	// Get file store
	s.mu.RLock()
	fileStore := s.fileStore
	storagePath := s.fileStoragePath
	s.mu.RUnlock()

	if fileStore == nil || storagePath == "" {
		log.Printf("CODEGEN_SKIP | reason=file_store_not_configured")
		return
	}

	userID := getUserID(r)

	// Determine classification from request context
	classification := r.Header.Get("X-Classification")
	if classification == "" {
		classification = "UNCLASSIFIED"
	}

	// Check if Docker sandbox is available
	mgr := s.getSandboxManager()
	useSandbox := mgr != nil && mgr.IsAvailable()

	for i, code := range codeBlocks {
		toolUseID := fmt.Sprintf("codegen_%d_%d", time.Now().UnixMilli(), i)

		// Emit codegen.start event
		if err := s.emitCodegenEvent(w, flusher, "codegen.start", map[string]interface{}{
			"tool_use_id":  toolUseID,
			"code_preview": truncateCodePreview(code, 200),
			"sandbox":      useSandbox,
		}); err != nil {
			log.Printf("CODEGEN_SSE_ERR | tool_use_id=%s event=start err=%v", toolUseID, err)
			return
		}

		if useSandbox {
			s.processCodegenBlockViaSandbox(ctx, w, flusher, code, toolUseID, fileStore, userID, classification)
		} else {
			s.processCodegenBlockViaHost(ctx, w, flusher, code, toolUseID, fileStore, userID)
		}
	}
}

// processCodegenBlockViaSandbox executes a single code block through Docker sandbox.
func (s *Server) processCodegenBlockViaSandbox(
	ctx context.Context,
	w http.ResponseWriter,
	flusher http.Flusher,
	code, toolUseID string,
	fileStore *files.FileMetadataStore,
	userID, classification string,
) {
	mgr := s.getSandboxManager()

	// Validate code
	if err := sandbox.ValidateCode(code, "python", classification); err != nil {
		_ = s.emitCodegenEvent(w, flusher, "codegen.error", map[string]interface{}{
			"tool_use_id": toolUseID,
			"error":       fmt.Sprintf("code validation failed: %s", err.Error()),
		})
		return
	}

	// Get or create sandbox
	conversationID := fmt.Sprintf("codegen_stream_%d", time.Now().UnixMilli())
	var sb *sandbox.Sandbox
	var err error

	pool := s.getSandboxPool()
	if pool != nil {
		sb, err = pool.Acquire(conversationID, classification)
	} else {
		config := sandbox.DefaultSandboxConfig()
		sb, err = mgr.CreateSandbox(conversationID, classification, config)
	}

	if err != nil {
		log.Printf("CODEGEN_STREAM_SANDBOX_ERR | error=%v (falling back to host)", err)
		s.processCodegenBlockViaHost(ctx, w, flusher, code, toolUseID, fileStore, userID)
		return
	}

	execReq := sandbox.ExecRequest{
		Code:     code,
		Language: "python",
		Timeout:  60,
	}

	result, err := mgr.ExecuteCode(sb.ID, execReq)
	if err != nil {
		_ = s.emitCodegenEvent(w, flusher, "codegen.error", map[string]interface{}{
			"tool_use_id": toolUseID,
			"error":       err.Error(),
		})
		return
	}

	if result.ExitCode != 0 && len(result.OutputFiles) == 0 {
		_ = s.emitCodegenEvent(w, flusher, "codegen.error", map[string]interface{}{
			"tool_use_id": toolUseID,
			"error":       fmt.Sprintf("exit code %d: %s", result.ExitCode, result.Stderr),
			"stderr":      result.Stderr,
		})
		return
	}

	// Download and store output files
	storedCount := 0
	for _, outFile := range result.OutputFiles {
		content, dlErr := mgr.DownloadFile(sb.ID, outFile.Path)
		if dlErr != nil {
			log.Printf("CODEGEN_STREAM_SANDBOX_DL_ERR | file=%s error=%v", outFile.Name, dlErr)
			continue
		}

		stored, storeErr := s.storeSandboxFile(ctx, fileStore, userID, outFile.Name, outFile.MIMEType, content)
		if storeErr != nil {
			log.Printf("CODEGEN_STREAM_SANDBOX_STORE_ERR | file=%s error=%v", outFile.Name, storeErr)
			continue
		}

		storedCount++
		_ = s.emitCodegenEvent(w, flusher, "codegen.file", map[string]interface{}{
			"tool_use_id": toolUseID,
			"file_id":     stored.FileID,
			"filename":    stored.Filename,
			"mime_type":   stored.MimeType,
			"size_bytes":  stored.Size,
			"url":         stored.URL,
		})
	}

	_ = s.emitCodegenEvent(w, flusher, "codegen.complete", map[string]interface{}{
		"tool_use_id": toolUseID,
		"exit_code":   result.ExitCode,
		"duration_ms": result.Duration.Milliseconds(),
		"files_count": storedCount,
		"stdout":      result.Stdout,
		"sandbox":     true,
	})

	log.Printf("CODEGEN_STREAM_SANDBOX_COMPLETE | tool_use_id=%s sandbox=%s files=%d duration=%v",
		toolUseID, sb.ID, storedCount, result.Duration)
}

// processCodegenBlockViaHost executes a single code block through the host-based executor.
func (s *Server) processCodegenBlockViaHost(
	ctx context.Context,
	w http.ResponseWriter,
	flusher http.Flusher,
	code, toolUseID string,
	fileStore *files.FileMetadataStore,
	userID string,
) {
	executor := &tools.CodeInterpreterExecutor{}
	params := map[string]interface{}{
		"code":    code,
		"timeout": 60,
	}

	result, err := executor.Execute(ctx, params)
	if err != nil || !result.Success {
		if result.TempDir != "" {
			os.RemoveAll(result.TempDir)
		}
		errMsg := "execution failed"
		stderrMsg := ""
		if err != nil {
			errMsg = err.Error()
		} else if result.Error != "" {
			errMsg = result.Error
		}

		log.Printf("CODEGEN_STREAM_ERROR | tool_use_id=%s error=%s", toolUseID, errMsg)
		_ = s.emitCodegenEvent(w, flusher, "codegen.error", map[string]interface{}{
			"tool_use_id": toolUseID,
			"error":       errMsg,
			"stderr":      stderrMsg,
		})
		return
	}

	// Parse result
	var execResult struct {
		Files  []tools.GeneratedFile `json:"files"`
		Stdout string                `json:"stdout"`
		Stderr string                `json:"stderr"`
	}
	if err := json.Unmarshal([]byte(result.Output), &execResult); err != nil {
		log.Printf("CODEGEN_STREAM_PARSE_ERROR | error=%v", err)
		if result.TempDir != "" {
			os.RemoveAll(result.TempDir)
		}
		return
	}

	// Store files and emit events
	storedCount := 0
	for _, genFile := range execResult.Files {
		stored, err := s.storeGeneratedFile(ctx, fileStore, userID, genFile)
		if err != nil {
			log.Printf("CODEGEN_STREAM_STORE_ERROR | file=%s error=%v", genFile.Filename, err)
			continue
		}

		storedCount++
		_ = s.emitCodegenEvent(w, flusher, "codegen.file", map[string]interface{}{
			"tool_use_id": toolUseID,
			"file_id":     stored.FileID,
			"filename":    stored.Filename,
			"mime_type":   stored.MimeType,
			"size_bytes":  stored.Size,
			"url":         stored.URL,
		})

		log.Printf("CODEGEN_STREAM_FILE | tool_use_id=%s file_id=%s filename=%s",
			toolUseID, stored.FileID, stored.Filename)
	}

	// Emit completion
	_ = s.emitCodegenEvent(w, flusher, "codegen.complete", map[string]interface{}{
		"tool_use_id": toolUseID,
		"exit_code":   0,
		"duration_ms": result.Duration.Milliseconds(),
		"files_count": storedCount,
		"stdout":      execResult.Stdout,
	})

	log.Printf("CODEGEN_STREAM_COMPLETE | tool_use_id=%s files=%d duration=%v",
		toolUseID, storedCount, result.Duration)

	// Clean up temp directory after files are copied
	if result.TempDir != "" {
		os.RemoveAll(result.TempDir)
	}
}

// emitCodegenEvent sends a named SSE event for code generation progress.
// Returns an error if the write fails (client disconnected).
func (s *Server) emitCodegenEvent(w http.ResponseWriter, flusher http.Flusher, eventName string, data map[string]interface{}) error {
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

// looksLikeDocGenCode checks if Python code appears to be document generation
// (imports python-docx, python-pptx, openpyxl, reportlab, or saves files).
func looksLikeDocGenCode(code string) bool {
	docGenPatterns := []string{
		"from docx",
		"from pptx",
		"from openpyxl",
		"from reportlab",
		"import docx",
		"import pptx",
		"import openpyxl",
		"import reportlab",
		"from fpdf",
		"import fpdf",
		"pdflatex",
		"xelatex",
		"lualatex",
		"\\documentclass",
		"\\begin{document}",
		".save(",
	}
	codeLower := strings.ToLower(code)
	for _, pattern := range docGenPatterns {
		if strings.Contains(codeLower, pattern) {
			return true
		}
	}
	return false
}

// truncateCodePreview truncates code to a preview length.
func truncateCodePreview(code string, maxLen int) string {
	if len(code) <= maxLen {
		return code
	}
	return code[:maxLen] + "..."
}

// stripMarkdownFences removes markdown code fences that LLMs sometimes include
// inside <codegen> tags. Handles ```python, ```py, and plain ``` fences.
var markdownFenceStartRegex = regexp.MustCompile("^```(?:python|py)?\\s*\\n?")
var markdownFenceEndRegex = regexp.MustCompile("\\n?```\\s*$")

func stripMarkdownFences(code string) string {
	code = markdownFenceStartRegex.ReplaceAllString(code, "")
	code = markdownFenceEndRegex.ReplaceAllString(code, "")
	return strings.TrimSpace(code)
}

// Note: getUserID(r) is defined in chat_handlers.go and reused here.
