// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package backend

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBackendError_Error(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		err      BackendError
		expected string
	}{
		{
			name:     "message only",
			err:      BackendError{Message: "something broke"},
			expected: "something broke",
		},
		{
			name:     "with backend",
			err:      BackendError{Backend: BackendOllama, Message: "connection failed"},
			expected: "ollama: connection failed",
		},
		{
			name:     "with cause",
			err:      BackendError{Message: "request failed", Cause: fmt.Errorf("timeout")},
			expected: "request failed: timeout",
		},
		{
			name:     "with backend and cause",
			err:      BackendError{Backend: BackendLlamaCpp, Message: "health check", Cause: fmt.Errorf("refused")},
			expected: "llamacpp: health check: refused",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.expected, tt.err.Error())
		})
	}
}

func TestBackendError_Unwrap(t *testing.T) {
	t.Parallel()

	cause := fmt.Errorf("root cause")
	err := &BackendError{Message: "wrapper", Cause: cause}

	unwrapped := errors.Unwrap(err)
	assert.Equal(t, cause, unwrapped)

	nilCause := &BackendError{Message: "no cause"}
	assert.Nil(t, errors.Unwrap(nilCause))
}

func TestSentinelErrors(t *testing.T) {
	t.Parallel()

	assert.Contains(t, ErrNotSupported.Error(), "not supported")
	assert.Contains(t, ErrNotConfigured.Error(), "not configured")
	assert.Contains(t, ErrServerNotRunning.Error(), "not running")
}

func TestNewNotSupportedError(t *testing.T) {
	t.Parallel()

	err := NewNotSupportedError(BackendLlamaCpp, "UnloadModel")
	require.Error(t, err)

	var be *BackendError
	require.True(t, errors.As(err, &be))
	assert.Equal(t, BackendLlamaCpp, be.Backend)
	assert.Contains(t, be.Message, "UnloadModel")
	assert.Contains(t, be.Message, "not supported")
}
