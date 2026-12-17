// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package sandbox provides isolated Docker container execution for code
// interpretation. CUI-classified sandboxes run completely air-gapped
// (--network none). When Docker is unavailable, the system falls back to
// the host-based CodeInterpreterExecutor.
package sandbox

import (
	"time"
)

// =============================================================================
// SANDBOX CONFIGURATION
// =============================================================================

// SandboxConfig defines the resource limits and security posture for a sandbox.
type SandboxConfig struct {
	// Image is the Docker image to use (e.g., "rigrun-sandbox:latest").
	Image string `json:"image"`

	// Memory is the memory limit (e.g., "512m").
	Memory string `json:"memory"`

	// CPUs is the CPU quota (e.g., "1.0").
	CPUs string `json:"cpus"`

	// PidsLimit is the maximum number of processes in the container.
	PidsLimit int64 `json:"pids_limit"`

	// NetworkMode is the Docker network mode ("none" for air-gapped, "bridge" for internet).
	NetworkMode string `json:"network_mode"`

	// ReadOnlyRootfs makes the container root filesystem read-only.
	ReadOnlyRootfs bool `json:"read_only_rootfs"`

	// Timeout is the maximum execution time for a single code execution.
	Timeout time.Duration `json:"timeout"`

	// WorkDir is the working directory inside the container.
	WorkDir string `json:"work_dir"`
}

// DefaultSandboxConfig returns a secure default configuration.
// CUI/FOUO traffic should override NetworkMode to "none".
func DefaultSandboxConfig() SandboxConfig {
	return SandboxConfig{
		Image:          "rigrun-sandbox:latest",
		Memory:         "512m",
		CPUs:           "1.0",
		PidsLimit:      100,
		NetworkMode:    "none",
		ReadOnlyRootfs: true,
		Timeout:        60 * time.Second,
		WorkDir:        "/workspace",
	}
}

// =============================================================================
// SANDBOX STATE
// =============================================================================

// Sandbox status constants.
const (
	StatusCreating  = "creating"
	StatusReady     = "ready"
	StatusExecuting = "executing"
	StatusStopped   = "stopped"
	StatusError     = "error"
)

// Sandbox represents a running Docker container used for code execution.
type Sandbox struct {
	// ID is the unique sandbox identifier (rigrun-generated UUID).
	ID string `json:"id"`

	// ContainerID is the Docker container ID.
	ContainerID string `json:"container_id"`

	// ConversationID links the sandbox to a conversation for affinity.
	ConversationID string `json:"conversation_id"`

	// Config is the sandbox configuration.
	Config SandboxConfig `json:"config"`

	// Status is the current sandbox state.
	Status string `json:"status"`

	// Classification is the data classification level for this sandbox.
	Classification string `json:"classification"`

	// CreatedBy is the user ID who created this sandbox.
	CreatedBy string `json:"created_by,omitempty"`

	// CreatedAt is when the sandbox was created.
	CreatedAt time.Time `json:"created_at"`

	// LastUsedAt is when code was last executed in this sandbox.
	LastUsedAt time.Time `json:"last_used_at"`
}

// =============================================================================
// EXECUTION REQUEST / RESULT
// =============================================================================

// ExecRequest describes a code execution request.
type ExecRequest struct {
	// Code is the source code to execute.
	Code string `json:"code"`

	// Language is the programming language ("python" or "javascript").
	Language string `json:"language"`

	// Timeout is the execution timeout in seconds (max 300).
	Timeout int `json:"timeout"`

	// Files is an optional list of file IDs to mount into the sandbox.
	Files []string `json:"files,omitempty"`
}

// ExecResult describes the outcome of a code execution.
type ExecResult struct {
	// ExitCode is the process exit code (0 = success).
	ExitCode int `json:"exit_code"`

	// Stdout is the captured standard output.
	Stdout string `json:"stdout"`

	// Stderr is the captured standard error.
	Stderr string `json:"stderr"`

	// OutputFiles lists files created in /workspace/output.
	OutputFiles []OutputFile `json:"output_files,omitempty"`

	// Duration is how long execution took.
	Duration time.Duration `json:"duration"`

	// Truncated indicates whether output was truncated to fit limits.
	Truncated bool `json:"truncated"`
}

// OutputFile describes a file produced by code execution.
type OutputFile struct {
	// Name is the base filename.
	Name string `json:"name"`

	// Path is the path inside the container.
	Path string `json:"path"`

	// SizeBytes is the file size.
	SizeBytes int64 `json:"size_bytes"`

	// MIMEType is the detected content type.
	MIMEType string `json:"mime_type"`
}

// =============================================================================
// MANAGER CONFIGURATION
// =============================================================================

// ManagerConfig controls the sandbox manager behavior.
type ManagerConfig struct {
	// ImageName is the Docker image to use for sandboxes.
	ImageName string

	// MaxSandboxes is the maximum number of concurrent sandboxes.
	MaxSandboxes int

	// IdleTimeout is how long an idle sandbox is kept alive.
	IdleTimeout time.Duration

	// MaxOutputBytes is the maximum combined stdout+stderr size.
	MaxOutputBytes int64
}

// DefaultManagerConfig returns sensible defaults for the manager.
func DefaultManagerConfig() ManagerConfig {
	return ManagerConfig{
		ImageName:      "rigrun-sandbox:latest",
		MaxSandboxes:   5,
		IdleTimeout:    30 * time.Minute,
		MaxOutputBytes: 10 * 1024 * 1024, // 10MB
	}
}
