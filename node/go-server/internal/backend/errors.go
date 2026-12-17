// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package backend

import "fmt"

// BackendError represents an error from a backend operation.
type BackendError struct {
	Backend BackendType
	Message string
	Cause   error
}

func (e *BackendError) Error() string {
	prefix := ""
	if e.Backend != "" {
		prefix = string(e.Backend) + ": "
	}
	if e.Cause != nil {
		return prefix + e.Message + ": " + e.Cause.Error()
	}
	return prefix + e.Message
}

func (e *BackendError) Unwrap() error {
	return e.Cause
}

// Sentinel errors for operations that a backend does not support.
var (
	// ErrNotSupported is returned when an operation is not supported by the backend.
	ErrNotSupported = &BackendError{Message: "operation not supported by this backend"}

	// ErrNotConfigured is returned when the backend is not properly configured.
	ErrNotConfigured = &BackendError{Message: "backend not configured"}

	// ErrServerNotRunning is returned when the backend server is unreachable.
	ErrServerNotRunning = &BackendError{Message: "backend server not running"}
)

// NewNotSupportedError creates a BackendError for an unsupported operation on a specific backend.
func NewNotSupportedError(backend BackendType, operation string) error {
	return &BackendError{
		Backend: backend,
		Message: fmt.Sprintf("operation %q not supported", operation),
	}
}
