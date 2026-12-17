// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// =============================================================================
// TEST HELPERS
// =============================================================================

// newTestServerWithWhisper creates a test server with whisper configured.
func newTestServerWithWhisper(t *testing.T, cfg *WhisperConfig) *Server {
	t.Helper()
	s := NewServer(0)
	s.whisperConfig = cfg
	return s
}

// createAudioMultipart creates a multipart form body with an "audio" field.
func createAudioMultipart(t *testing.T, filename string, data []byte) (*bytes.Buffer, string) {
	t.Helper()

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)

	part, err := writer.CreateFormFile("audio", filename)
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	part.Write(data)
	writer.Close()

	return body, writer.FormDataContentType()
}

// =============================================================================
// TESTS
// =============================================================================

func TestHandleTranscribeAudio_MissingFile(t *testing.T) {	t.Parallel()

	s := newTestServerWithWhisper(t, &WhisperConfig{
		Enabled:    true,
		BinaryPath: "/usr/bin/whisper",
		ModelDir:   "/models",
		Model:      "base.en",
	})

	// Send a multipart form without the "audio" field
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	writer.WriteField("language", "en")
	writer.Close()

	req := httptest.NewRequest("POST", "/v1/audio/transcribe", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	w := httptest.NewRecorder()

	s.handleTranscribeAudio(w, req)

	resp := w.Result()
	if resp.StatusCode != http.StatusBadRequest {
		respBody, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 400, got %d: %s", resp.StatusCode, string(respBody))
	}

	var problem ProblemDetails
	json.NewDecoder(resp.Body).Decode(&problem)
	if problem.Status != 400 {
		t.Errorf("expected problem status 400, got %d", problem.Status)
	}
}

func TestHandleTranscribeAudio_TooLarge(t *testing.T) {	t.Parallel()

	s := newTestServerWithWhisper(t, &WhisperConfig{
		Enabled:    true,
		BinaryPath: "/usr/bin/whisper",
		ModelDir:   "/models",
		Model:      "base.en",
	})

	// Create a body that exceeds 25MB
	// We use a reader that pretends to be large rather than allocating 26MB
	largeData := make([]byte, MaxAudioUploadSize+1024)
	body, ct := createAudioMultipart(t, "large.wav", largeData)

	req := httptest.NewRequest("POST", "/v1/audio/transcribe", body)
	req.Header.Set("Content-Type", ct)
	w := httptest.NewRecorder()

	s.handleTranscribeAudio(w, req)

	resp := w.Result()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		respBody, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 413, got %d: %s", resp.StatusCode, string(respBody))
	}
}

func TestHandleTranscribeAudio_ValidUpload(t *testing.T) {	t.Parallel()

	// Use local whisper path with a nonexistent binary.
	// The handler should pass all validation (multipart parsing, file extraction)
	// and only fail at the transcription step (500), proving the request flow works.
	s := newTestServerWithWhisper(t, &WhisperConfig{
		Enabled:    true,
		BinaryPath: "/nonexistent/whisper",
		ModelDir:   "/nonexistent/models",
		Model:      "base.en",
	})

	body, ct := createAudioMultipart(t, "test.wav", []byte("fake audio data"))

	req := httptest.NewRequest("POST", "/v1/audio/transcribe", body)
	req.Header.Set("Content-Type", ct)
	w := httptest.NewRecorder()

	s.handleTranscribeAudio(w, req)

	resp := w.Result()
	// Should get past validation (not 400/413) and fail at transcription (500).
	if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusRequestEntityTooLarge {
		respBody, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected non-validation error, got %d: %s", resp.StatusCode, string(respBody))
	}
	if resp.StatusCode != http.StatusInternalServerError {
		respBody, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 500 (binary not found), got %d: %s", resp.StatusCode, string(respBody))
	}
}

func TestTranscribeLocal_BinaryNotFound(t *testing.T) {	t.Parallel()

	s := newTestServerWithWhisper(t, &WhisperConfig{
		Enabled:    true,
		BinaryPath: "/nonexistent/whisper-binary",
		ModelDir:   "/nonexistent/models",
		Model:      "base.en",
	})

	_, _, err := s.transcribeLocal("/dev/null", "en", 1024)
	if err == nil {
		t.Fatal("expected error when binary not found, got nil")
	}

	if !strings.Contains(err.Error(), "whisper binary failed") {
		t.Errorf("expected 'whisper binary failed' in error, got: %v", err)
	}
}

func TestWhisperHealthStatus(t *testing.T) {	t.Parallel()

	tests := []struct {
		name       string
		config     *WhisperConfig
		wantField  bool
		wantStatus string
		wantMode   string
	}{
		{
			name:      "no config",
			config:    nil,
			wantField: false,
		},
		{
			name:      "disabled",
			config:    &WhisperConfig{Enabled: false},
			wantField: false,
		},
		{
			name: "enabled local",
			config: &WhisperConfig{
				Enabled:    true,
				BinaryPath: "/usr/bin/whisper",
				Model:      "base.en",
			},
			wantField:  true,
			wantStatus: "enabled",
			wantMode:   "local",
		},
		{
			name: "enabled openai",
			config: &WhisperConfig{
				Enabled:      true,
				UseOpenAI:    true,
				OpenAIAPIKey: "sk-test",
				Model:        "whisper-1",
			},
			wantField:  true,
			wantStatus: "enabled",
			wantMode:   "openai",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {			t.Parallel()

			s := NewServer(0)
			s.whisperConfig = tt.config

			req := httptest.NewRequest("GET", "/health", nil)
			w := httptest.NewRecorder()

			s.handleHealth(w, req)

			resp := w.Result()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("expected 200, got %d", resp.StatusCode)
			}

			var health HealthResponse
			json.NewDecoder(resp.Body).Decode(&health)

			if tt.wantField {
				if health.Whisper == nil {
					t.Fatal("expected whisper field in health response, got nil")
				}
				if health.Whisper.Status != tt.wantStatus {
					t.Errorf("expected whisper status %q, got %q", tt.wantStatus, health.Whisper.Status)
				}
				if health.Whisper.Mode != tt.wantMode {
					t.Errorf("expected whisper mode %q, got %q", tt.wantMode, health.Whisper.Mode)
				}
			} else {
				if health.Whisper != nil {
					t.Errorf("expected no whisper field, got %+v", health.Whisper)
				}
			}
		})
	}
}

func TestHandleTranscribeAudio_NotConfigured(t *testing.T) {	t.Parallel()

	s := NewServer(0)
	// No whisper config set

	body, ct := createAudioMultipart(t, "test.wav", []byte("audio"))
	req := httptest.NewRequest("POST", "/v1/audio/transcribe", body)
	req.Header.Set("Content-Type", ct)
	w := httptest.NewRecorder()

	s.handleTranscribeAudio(w, req)

	resp := w.Result()
	if resp.StatusCode != http.StatusServiceUnavailable {
		respBody, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 503, got %d: %s", resp.StatusCode, string(respBody))
	}
}
