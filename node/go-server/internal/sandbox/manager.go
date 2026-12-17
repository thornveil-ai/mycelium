// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package sandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"crypto/rand"
	"encoding/hex"
)

// =============================================================================
// MANAGER: Docker container lifecycle management
//
// Uses os/exec to call the Docker CLI directly, avoiding the Docker Go SDK
// dependency. All container operations are performed through `docker` commands.
// =============================================================================

// Manager manages the lifecycle of sandbox Docker containers.
type Manager struct {
	// sandboxes maps sandbox ID -> *Sandbox
	sandboxes map[string]*Sandbox

	// conversationMap maps conversation ID -> sandbox ID for affinity
	conversationMap map[string]string

	mu     sync.RWMutex
	config ManagerConfig

	// available indicates whether Docker is reachable
	available bool

	// stopCleanup signals the idle cleanup goroutine to stop
	stopCleanup chan struct{}
}

// NewManager creates a new sandbox manager. It pings Docker to determine
// availability. If Docker is unreachable, the manager still initializes
// but IsAvailable() returns false, triggering host-based fallback.
func NewManager(config ManagerConfig) *Manager {
	if config.MaxSandboxes <= 0 {
		config.MaxSandboxes = DefaultManagerConfig().MaxSandboxes
	}
	if config.IdleTimeout <= 0 {
		config.IdleTimeout = DefaultManagerConfig().IdleTimeout
	}
	if config.MaxOutputBytes <= 0 {
		config.MaxOutputBytes = DefaultManagerConfig().MaxOutputBytes
	}
	if config.ImageName == "" {
		config.ImageName = DefaultManagerConfig().ImageName
	}

	m := &Manager{
		sandboxes:       make(map[string]*Sandbox),
		conversationMap: make(map[string]string),
		config:          config,
		stopCleanup:     make(chan struct{}),
	}

	// Check Docker availability by pinging the daemon
	m.available = m.pingDocker()
	if m.available {
		log.Printf("SANDBOX_MANAGER | docker_available=true image=%s max_sandboxes=%d",
			config.ImageName, config.MaxSandboxes)
	} else {
		log.Printf("SANDBOX_MANAGER | docker_available=false (will fall back to host-based execution)")
	}

	// Start idle cleanup goroutine
	go m.cleanupIdle()

	return m
}

// IsAvailable returns whether Docker is usable for sandbox execution.
func (m *Manager) IsAvailable() bool {
	return m.available
}

// =============================================================================
// SANDBOX LIFECYCLE
// =============================================================================

// CreateSandbox creates and starts a new Docker container for code execution.
// The container is configured with security hardening appropriate to the
// classification level.
func (m *Manager) CreateSandbox(conversationID, classification string, config SandboxConfig) (*Sandbox, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	// Check sandbox limit
	if len(m.sandboxes) >= m.config.MaxSandboxes {
		return nil, fmt.Errorf("sandbox limit reached (%d/%d)", len(m.sandboxes), m.config.MaxSandboxes)
	}

	// Check conversation affinity
	if existingID, ok := m.conversationMap[conversationID]; ok {
		if sb, exists := m.sandboxes[existingID]; exists && sb.Status == StatusReady {
			sb.LastUsedAt = time.Now()
			return sb, nil
		}
		// Stale mapping; clean up
		delete(m.conversationMap, conversationID)
	}

	// Generate sandbox ID
	sandboxID := generateSandboxID()

	// Apply classification-based security
	securityArgs, err := SecurityArgsForClassification(classification)
	if err != nil {
		return nil, fmt.Errorf("classification policy: %w", err)
	}

	// Override network mode from security policy
	for i, arg := range securityArgs {
		if arg == "--network" && i+1 < len(securityArgs) {
			config.NetworkMode = securityArgs[i+1]
			break
		}
	}

	sb := &Sandbox{
		ID:             sandboxID,
		ConversationID: conversationID,
		Config:         config,
		Status:         StatusCreating,
		Classification: classification,
		CreatedAt:      time.Now(),
		LastUsedAt:     time.Now(),
	}

	// Build docker run command
	args := m.buildDockerRunArgs(sandboxID, config, securityArgs)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "docker", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		sb.Status = StatusError
		return nil, fmt.Errorf("docker run failed: %w (stderr: %s)", err, strings.TrimSpace(stderr.String()))
	}

	sb.ContainerID = strings.TrimSpace(stdout.String())
	sb.Status = StatusReady

	m.sandboxes[sandboxID] = sb
	if conversationID != "" {
		m.conversationMap[conversationID] = sandboxID
	}

	log.Printf("SANDBOX_CREATED | id=%s container=%s classification=%s network=%s",
		sandboxID, truncateContainerID(sb.ContainerID), classification, config.NetworkMode)

	return sb, nil
}

// GetSandbox returns the sandbox with the given ID.
func (m *Manager) GetSandbox(id string) (*Sandbox, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	sb, ok := m.sandboxes[id]
	if !ok {
		return nil, fmt.Errorf("sandbox not found: %s", id)
	}
	return sb, nil
}

// GetSandboxForConversation returns an existing sandbox for a conversation, if any.
func (m *Manager) GetSandboxForConversation(conversationID string) (*Sandbox, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	sandboxID, ok := m.conversationMap[conversationID]
	if !ok {
		return nil, false
	}
	sb, exists := m.sandboxes[sandboxID]
	if !exists || sb.Status != StatusReady {
		return nil, false
	}
	return sb, true
}

// StopSandbox stops and removes a sandbox container.
func (m *Manager) StopSandbox(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.stopSandboxLocked(id)
}

// stopSandboxLocked stops a sandbox (caller must hold m.mu write lock).
func (m *Manager) stopSandboxLocked(id string) error {
	sb, ok := m.sandboxes[id]
	if !ok {
		return fmt.Errorf("sandbox not found: %s", id)
	}

	// Stop and remove the container
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "docker", "rm", "-f", sb.ContainerID)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		log.Printf("SANDBOX_STOP_WARN | id=%s error=%v stderr=%s", id, err, strings.TrimSpace(stderr.String()))
		// Continue cleanup even if docker rm fails (container may already be gone)
	}

	sb.Status = StatusStopped

	// Clean up maps
	if sb.ConversationID != "" {
		delete(m.conversationMap, sb.ConversationID)
	}
	delete(m.sandboxes, id)

	log.Printf("SANDBOX_STOPPED | id=%s container=%s", id, truncateContainerID(sb.ContainerID))
	return nil
}

// =============================================================================
// CODE EXECUTION
// =============================================================================

// ExecuteCode runs code in a sandbox container and returns the result.
func (m *Manager) ExecuteCode(sandboxID string, req ExecRequest) (*ExecResult, error) {
	m.mu.Lock()
	sb, ok := m.sandboxes[sandboxID]
	if !ok {
		m.mu.Unlock()
		return nil, fmt.Errorf("sandbox not found: %s", sandboxID)
	}
	sb.Status = StatusExecuting
	sb.LastUsedAt = time.Now()
	m.mu.Unlock()

	defer func() {
		m.mu.Lock()
		if s, exists := m.sandboxes[sandboxID]; exists {
			s.Status = StatusReady
		}
		m.mu.Unlock()
	}()

	start := time.Now()

	// Determine the execution command based on language
	interpreter, ext, err := resolveInterpreter(req.Language)
	if err != nil {
		return nil, err
	}

	// Calculate timeout
	timeout := time.Duration(req.Timeout) * time.Second
	if timeout <= 0 || timeout > 5*time.Minute {
		timeout = sb.Config.Timeout
	}

	// Write the code file into the container
	scriptName := fmt.Sprintf("script%s", ext)
	scriptPath := filepath.ToSlash(filepath.Join(sb.Config.WorkDir, scriptName))

	if err := m.writeFileToContainer(sb.ContainerID, scriptPath, []byte(req.Code)); err != nil {
		return nil, fmt.Errorf("failed to write script: %w", err)
	}

	// Execute the script
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	execArgs := []string{
		"exec", sb.ContainerID,
		interpreter, scriptPath,
	}

	cmd := exec.CommandContext(ctx, "docker", execArgs...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	execErr := cmd.Run()
	duration := time.Since(start)

	// Capture and truncate output
	stdoutStr, stdoutTruncated := SanitizeOutput(stdout.String(), m.config.MaxOutputBytes)
	stderrStr, stderrTruncated := SanitizeOutput(stderr.String(), m.config.MaxOutputBytes)

	result := &ExecResult{
		Stdout:    stdoutStr,
		Stderr:    stderrStr,
		Duration:  duration,
		Truncated: stdoutTruncated || stderrTruncated,
	}

	if ctx.Err() == context.DeadlineExceeded {
		result.ExitCode = 124 // Timeout exit code (consistent with GNU timeout)
		result.Stderr = fmt.Sprintf("execution timed out after %v\n%s", timeout, stderrStr)
		return result, nil
	}

	if execErr != nil {
		// Try to extract exit code
		if exitErr, ok := execErr.(*exec.ExitError); ok {
			result.ExitCode = exitErr.ExitCode()
		} else {
			result.ExitCode = 1
		}
	}

	// List output files
	outputFiles, err := m.ListOutputFiles(sandboxID)
	if err == nil {
		result.OutputFiles = outputFiles
	}

	log.Printf("SANDBOX_EXEC | id=%s lang=%s exit=%d duration=%v files=%d truncated=%v",
		sandboxID, req.Language, result.ExitCode, duration, len(result.OutputFiles), result.Truncated)

	return result, nil
}

// ExecuteCodeStream runs code with real-time output streaming via callbacks.
func (m *Manager) ExecuteCodeStream(sandboxID string, req ExecRequest, onOutput func(stream string, data string)) error {
	m.mu.Lock()
	sb, ok := m.sandboxes[sandboxID]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("sandbox not found: %s", sandboxID)
	}
	sb.Status = StatusExecuting
	sb.LastUsedAt = time.Now()
	m.mu.Unlock()

	defer func() {
		m.mu.Lock()
		if s, exists := m.sandboxes[sandboxID]; exists {
			s.Status = StatusReady
		}
		m.mu.Unlock()
	}()

	// Determine the execution command
	interpreter, ext, err := resolveInterpreter(req.Language)
	if err != nil {
		return err
	}

	// Calculate timeout
	timeout := time.Duration(req.Timeout) * time.Second
	if timeout <= 0 || timeout > 5*time.Minute {
		timeout = sb.Config.Timeout
	}

	// Write code into container
	scriptName := fmt.Sprintf("script%s", ext)
	scriptPath := filepath.ToSlash(filepath.Join(sb.Config.WorkDir, scriptName))

	if err := m.writeFileToContainer(sb.ContainerID, scriptPath, []byte(req.Code)); err != nil {
		return fmt.Errorf("failed to write script: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	execArgs := []string{
		"exec", sb.ContainerID,
		interpreter, scriptPath,
	}

	cmd := exec.CommandContext(ctx, "docker", execArgs...)

	// Set up pipes for real-time streaming
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("stdout pipe: %w", err)
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return fmt.Errorf("stderr pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("exec start: %w", err)
	}

	// Stream stdout and stderr concurrently
	var wg sync.WaitGroup
	wg.Add(2)

	go func() {
		defer wg.Done()
		buf := make([]byte, 4096)
		for {
			n, err := stdoutPipe.Read(buf)
			if n > 0 {
				onOutput("stdout", string(buf[:n]))
			}
			if err != nil {
				break
			}
		}
	}()

	go func() {
		defer wg.Done()
		buf := make([]byte, 4096)
		for {
			n, err := stderrPipe.Read(buf)
			if n > 0 {
				onOutput("stderr", string(buf[:n]))
			}
			if err != nil {
				break
			}
		}
	}()

	wg.Wait()

	if err := cmd.Wait(); err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			onOutput("stderr", fmt.Sprintf("\nexecution timed out after %v", timeout))
		}
		// Non-zero exit is not necessarily a fatal error
	}

	return nil
}

// =============================================================================
// FILE OPERATIONS
// =============================================================================

// UploadFile copies a file into the sandbox container's workspace.
func (m *Manager) UploadFile(sandboxID string, name string, content []byte) error {
	m.mu.RLock()
	sb, ok := m.sandboxes[sandboxID]
	m.mu.RUnlock()
	if !ok {
		return fmt.Errorf("sandbox not found: %s", sandboxID)
	}

	destPath := filepath.ToSlash(filepath.Join(sb.Config.WorkDir, name))
	return m.writeFileToContainer(sb.ContainerID, destPath, content)
}

// ListOutputFiles lists files in the container's /workspace/output directory.
func (m *Manager) ListOutputFiles(sandboxID string) ([]OutputFile, error) {
	m.mu.RLock()
	sb, ok := m.sandboxes[sandboxID]
	m.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("sandbox not found: %s", sandboxID)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// List files in /workspace/output and /workspace with details
	// Use find to get file info in a parseable format
	cmd := exec.CommandContext(ctx, "docker", "exec", sb.ContainerID,
		"find", sb.Config.WorkDir, "-maxdepth", "2", "-type", "f",
		"-not", "-name", "script.*",
		"-printf", "%p\\t%s\\n",
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		// find may not exist; try ls as fallback
		return m.listOutputFilesFallback(sb)
	}

	var files []OutputFile
	for _, line := range strings.Split(strings.TrimSpace(stdout.String()), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 2)
		if len(parts) != 2 {
			continue
		}
		path := parts[0]
		name := filepath.Base(path)

		var size int64
		fmt.Sscanf(parts[1], "%d", &size)

		if size == 0 {
			continue
		}

		files = append(files, OutputFile{
			Name:      name,
			Path:      path,
			SizeBytes: size,
			MIMEType:  guessMIMEType(name),
		})
	}

	return files, nil
}

// listOutputFilesFallback uses `ls` when `find -printf` is unavailable.
func (m *Manager) listOutputFilesFallback(sb *Sandbox) ([]OutputFile, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "docker", "exec", sb.ContainerID,
		"ls", "-la", "--time-style=+%s", sb.Config.WorkDir,
	)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout

	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("ls failed: %w", err)
	}

	var files []OutputFile
	for _, line := range strings.Split(stdout.String(), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 7 {
			continue
		}
		name := fields[len(fields)-1]
		if name == "." || name == ".." || strings.HasPrefix(name, "script.") {
			continue
		}

		var size int64
		fmt.Sscanf(fields[4], "%d", &size)
		if size == 0 {
			continue
		}

		files = append(files, OutputFile{
			Name:      name,
			Path:      filepath.ToSlash(filepath.Join(sb.Config.WorkDir, name)),
			SizeBytes: size,
			MIMEType:  guessMIMEType(name),
		})
	}

	return files, nil
}

// DownloadFile reads a file from the sandbox container.
func (m *Manager) DownloadFile(sandboxID, path string) ([]byte, error) {
	m.mu.RLock()
	sb, ok := m.sandboxes[sandboxID]
	m.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("sandbox not found: %s", sandboxID)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Use docker cp to get the file
	// docker cp produces a tar archive; we pipe through tar to extract
	cmd := exec.CommandContext(ctx, "docker", "cp", fmt.Sprintf("%s:%s", sb.ContainerID, path), "-")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("docker cp failed: %w (stderr: %s)", err, strings.TrimSpace(stderr.String()))
	}

	// docker cp outputs a tar archive to stdout; extract it
	return extractTarContent(stdout.Bytes())
}

// =============================================================================
// CLEANUP
// =============================================================================

// Cleanup stops all sandboxes. Called on server shutdown.
func (m *Manager) Cleanup() {
	close(m.stopCleanup)

	m.mu.Lock()
	defer m.mu.Unlock()

	ids := make([]string, 0, len(m.sandboxes))
	for id := range m.sandboxes {
		ids = append(ids, id)
	}
	for _, id := range ids {
		if err := m.stopSandboxLocked(id); err != nil {
			log.Printf("SANDBOX_CLEANUP_WARN | id=%s error=%v", id, err)
		}
	}

	log.Printf("SANDBOX_CLEANUP | all sandboxes stopped")
}

// cleanupIdle periodically stops sandboxes that have been idle too long.
func (m *Manager) cleanupIdle() {
	ticker := time.NewTicker(1 * time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-m.stopCleanup:
			return
		case <-ticker.C:
			m.mu.Lock()
			var toStop []string
			for id, sb := range m.sandboxes {
				if sb.Status == StatusReady && time.Since(sb.LastUsedAt) > m.config.IdleTimeout {
					toStop = append(toStop, id)
				}
			}
			for _, id := range toStop {
				log.Printf("SANDBOX_IDLE_CLEANUP | id=%s idle_for=%v", id, time.Since(m.sandboxes[id].LastUsedAt))
				_ = m.stopSandboxLocked(id)
			}
			m.mu.Unlock()
		}
	}
}

// =============================================================================
// DOCKER CLI HELPERS
// =============================================================================

// pingDocker checks if the Docker daemon is reachable.
func (m *Manager) pingDocker() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "docker", "info", "--format", "{{.ServerVersion}}")
	var stdout bytes.Buffer
	cmd.Stdout = &stdout

	if err := cmd.Run(); err != nil {
		return false
	}
	return strings.TrimSpace(stdout.String()) != ""
}

// buildDockerRunArgs constructs the `docker run` arguments with full
// security hardening. This is the core security boundary.
func (m *Manager) buildDockerRunArgs(sandboxID string, config SandboxConfig, securityArgs []string) []string {
	args := []string{
		"run", "-d",
		"--name", sandboxID,
	}

	// Security hardening (always applied)
	args = append(args,
		"--cap-drop", "ALL",
		"--security-opt", "no-new-privileges:true",
		"--user", "1000:1000",
	)

	// Read-only root filesystem with writable tmpfs mounts
	if config.ReadOnlyRootfs {
		args = append(args, "--read-only")
		args = append(args,
			"--tmpfs", "/tmp:rw,noexec,nosuid,size=100m",
			"--tmpfs", fmt.Sprintf("%s:rw,noexec,nosuid,size=200m", config.WorkDir),
		)
	}

	// Resource limits
	if config.Memory != "" {
		args = append(args, "--memory", config.Memory)
	}
	if config.CPUs != "" {
		args = append(args, "--cpus", config.CPUs)
	}
	if config.PidsLimit > 0 {
		args = append(args, "--pids-limit", fmt.Sprintf("%d", config.PidsLimit))
	}

	// Classification-based security args (network mode, etc.)
	args = append(args, securityArgs...)

	// Image and command
	image := config.Image
	if image == "" {
		image = m.config.ImageName
	}
	args = append(args, image, "sleep", "infinity")

	return args
}

// writeFileToContainer writes content to a file inside a running container.
// Uses `docker exec sh -c 'cat > path'` with stdin piped.
func (m *Manager) writeFileToContainer(containerID, destPath string, content []byte) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Use docker exec with a shell to write the file via stdin
	// Escape single quotes to prevent command injection
	safePath := strings.ReplaceAll(destPath, "'", "'\\''")
	cmd := exec.CommandContext(ctx, "docker", "exec", "-i", containerID,
		"sh", "-c", fmt.Sprintf("cat > '%s'", safePath))
	cmd.Stdin = bytes.NewReader(content)

	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return fmt.Errorf("write file: %w (stderr: %s)", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// =============================================================================
// UTILITY FUNCTIONS
// =============================================================================

// generateSandboxID creates a unique sandbox identifier.
func generateSandboxID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("sb_%d", time.Now().UnixNano())
	}
	return "sb_" + hex.EncodeToString(b)
}

// truncateContainerID returns the first 12 characters of a container ID.
func truncateContainerID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

// resolveInterpreter returns the interpreter command and file extension for a language.
func resolveInterpreter(language string) (interpreter, ext string, err error) {
	switch strings.ToLower(language) {
	case "python", "py", "python3":
		return "python3", ".py", nil
	case "javascript", "js", "node":
		return "node", ".js", nil
	default:
		return "", "", fmt.Errorf("unsupported language: %s (supported: python, javascript)", language)
	}
}

// GuessMIMEType returns a MIME type based on file extension.
// Exported for use by sandbox_handlers.go.
func GuessMIMEType(name string) string {
	return guessMIMEType(name)
}

// guessMIMEType returns a MIME type based on file extension.
func guessMIMEType(name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	mimeTypes := map[string]string{
		".py":   "text/x-python",
		".js":   "text/javascript",
		".json": "application/json",
		".csv":  "text/csv",
		".txt":  "text/plain",
		".md":   "text/markdown",
		".html": "text/html",
		".xml":  "application/xml",
		".png":  "image/png",
		".jpg":  "image/jpeg",
		".jpeg": "image/jpeg",
		".gif":  "image/gif",
		".svg":  "image/svg+xml",
		".pdf":  "application/pdf",
		".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
		".pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
		".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
		".zip":  "application/zip",
		".tar":  "application/x-tar",
	}
	if mime, ok := mimeTypes[ext]; ok {
		return mime
	}
	return "application/octet-stream"
}

// extractTarContent extracts the first file from a tar archive (from docker cp output).
func extractTarContent(tarData []byte) ([]byte, error) {
	// docker cp outputs a tar archive; parse it minimally
	// The tar format has a 512-byte header followed by file content.
	if len(tarData) < 512 {
		return nil, fmt.Errorf("tar data too small (%d bytes)", len(tarData))
	}

	// Read file size from the header (bytes 124-135, octal ASCII)
	sizeField := strings.TrimRight(string(tarData[124:136]), "\x00 ")
	var size int64
	if _, err := fmt.Sscanf(sizeField, "%o", &size); err != nil {
		return nil, fmt.Errorf("invalid tar header size: %w", err)
	}

	if size <= 0 {
		return nil, fmt.Errorf("empty file in tar archive")
	}

	start := int64(512) // Content starts after header
	end := start + size
	if end > int64(len(tarData)) {
		return nil, fmt.Errorf("tar content truncated (need %d, have %d)", end, len(tarData))
	}

	return tarData[start:end], nil
}

// SandboxInfo returns a JSON-serializable summary of all active sandboxes.
func (m *Manager) SandboxInfo() []map[string]interface{} {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var info []map[string]interface{}
	for _, sb := range m.sandboxes {
		info = append(info, map[string]interface{}{
			"id":              sb.ID,
			"container_id":    truncateContainerID(sb.ContainerID),
			"conversation_id": sb.ConversationID,
			"status":          sb.Status,
			"classification":  sb.Classification,
			"network":         sb.Config.NetworkMode,
			"created_at":      sb.CreatedAt.Format(time.RFC3339),
			"last_used_at":    sb.LastUsedAt.Format(time.RFC3339),
		})
	}
	return info
}

// ActiveCount returns the number of active sandboxes.
func (m *Manager) ActiveCount() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.sandboxes)
}

// Ensure Manager methods use json package for SandboxInfo
var _ = json.Marshal
