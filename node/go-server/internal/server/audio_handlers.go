// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// =============================================================================
// CONSTANTS & TYPES
// =============================================================================

// MaxAudioUploadSize is the maximum allowed size for audio uploads (25 MB).
const MaxAudioUploadSize = 25 << 20 // 25 MB

// WhisperConfig holds configuration for the Whisper transcription backend.
type WhisperConfig struct {
	Enabled      bool   `json:"enabled"`
	BinaryPath   string `json:"binary_path"`
	ModelDir     string `json:"model_dir"`
	Model        string `json:"model"` // e.g. "base.en"
	UseOpenAI    bool   `json:"use_openai"`
	OpenAIAPIKey string `json:"-"` // never serialize
}

// TranscriptionResponse is the JSON response for a successful transcription.
type TranscriptionResponse struct {
	Text         string  `json:"text"`
	Language     string  `json:"language"`
	DurationSecs float64 `json:"duration_secs"`
}

// openAITranscriptionResponse is the JSON shape returned by the OpenAI API.
type openAITranscriptionResponse struct {
	Text string `json:"text"`
}

// =============================================================================
// POST /v1/audio/transcribe
// =============================================================================

// handleTranscribeAudio handles POST /v1/audio/transcribe.
// Accepts multipart/form-data with field "audio" (required) and "language" (optional, default "en").
func (s *Server) handleTranscribeAudio(w http.ResponseWriter, r *http.Request) {
	userID := getUserID(r)

	// Check that whisper is configured and enabled
	s.mu.RLock()
	cfg := s.whisperConfig
	s.mu.RUnlock()

	if cfg == nil || !cfg.Enabled {
		s.writeProblem(w, ProblemServerUnavailable("audio transcription not configured"))
		return
	}

	// Limit request body to 25 MB
	r.Body = http.MaxBytesReader(w, r.Body, MaxAudioUploadSize)

	// Parse multipart form
	if err := r.ParseMultipartForm(MaxAudioUploadSize); err != nil {
		// Distinguish body-too-large from other parse errors
		if strings.Contains(err.Error(), "too large") || strings.Contains(err.Error(), "http: request body too large") {
			s.writeProblem(w, ProblemValidationBodyTooLarge(MaxAudioUploadSize))
			return
		}
		s.writeProblem(w, ProblemValidationInvalidBody(err))
		return
	}

	// Extract "audio" form file
	file, handler, err := r.FormFile("audio")
	if err != nil {
		s.writeProblem(w, ProblemValidationInvalidParameter("audio", "audio file is required in multipart form field 'audio'"))
		return
	}
	defer file.Close()

	// Language hint (default "en")
	language := r.FormValue("language")
	if language == "" {
		language = "en"
	}

	// Write audio to a temporary file
	tmpFile, err := os.CreateTemp("", "rigrun-audio-*"+filepath.Ext(handler.Filename))
	if err != nil {
		log.Printf("AUDIO_TRANSCRIBE | user=%s error=create_temp: %v", userID, err)
		s.writeProblem(w, ProblemServerInternal(err))
		return
	}
	defer func() {
		if err := os.Remove(tmpFile.Name()); err != nil && !os.IsNotExist(err) {
			log.Printf("DEBUG: temp cleanup: %v", err)
		}
	}()

	written, err := io.Copy(tmpFile, file)
	tmpFile.Close()
	if err != nil {
		log.Printf("AUDIO_TRANSCRIBE | user=%s error=write_temp: %v", userID, err)
		s.writeProblem(w, ProblemServerInternal(err))
		return
	}

	// Dispatch to the appropriate backend
	var text string
	var durationSecs float64

	if cfg.UseOpenAI {
		text, durationSecs, err = s.transcribeOpenAI(tmpFile.Name(), language)
	} else {
		text, durationSecs, err = s.transcribeLocal(tmpFile.Name(), language, written)
	}

	if err != nil {
		log.Printf("AUDIO_TRANSCRIBE | user=%s error=transcribe: %v", userID, err)
		s.writeProblem(w, ProblemServerInternal(err))
		return
	}

	log.Printf("AUDIO_TRANSCRIBE | user=%s language=%s duration=%.1fs len=%d", userID, language, durationSecs, len(text))

	s.writeJSON(w, http.StatusOK, TranscriptionResponse{
		Text:         text,
		Language:     language,
		DurationSecs: durationSecs,
	})
}

// =============================================================================
// LOCAL WHISPER.CPP BACKEND
// =============================================================================

// transcribeLocal runs the whisper.cpp binary to transcribe audio.
func (s *Server) transcribeLocal(audioPath, language string, fileSize int64) (string, float64, error) {
	s.mu.RLock()
	cfg := s.whisperConfig
	s.mu.RUnlock()

	modelPath := filepath.Join(cfg.ModelDir, cfg.Model+".bin")

	// Use a context with timeout to prevent the whisper binary from hanging forever.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	cmd := exec.CommandContext(ctx,
		cfg.BinaryPath,
		"-m", modelPath,
		"-l", language,
		"-f", audioPath,
		"--no-timestamps",
		"--output-txt",
	)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return "", 0, fmt.Errorf("whisper binary timed out after 5 minutes")
		}
		return "", 0, fmt.Errorf("whisper binary failed: %w (stderr: %s)", err, stderr.String())
	}

	text := strings.TrimSpace(stdout.String())

	// Estimate duration from file size assuming 16kHz 16-bit mono PCM
	durationSecs := float64(fileSize) / (16000 * 2)

	return text, durationSecs, nil
}

// =============================================================================
// OPENAI WHISPER API BACKEND
// =============================================================================

// transcribeOpenAI sends the audio file to the OpenAI Whisper API.
func (s *Server) transcribeOpenAI(audioPath, language string) (string, float64, error) {
	s.mu.RLock()
	cfg := s.whisperConfig
	s.mu.RUnlock()

	// Open audio file
	f, err := os.Open(audioPath)
	if err != nil {
		return "", 0, fmt.Errorf("open audio file: %w", err)
	}
	defer f.Close()

	// Get file size for duration estimate
	fi, err := f.Stat()
	if err != nil {
		return "", 0, fmt.Errorf("stat audio file: %w", err)
	}

	// Build multipart form
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)

	part, err := writer.CreateFormFile("file", filepath.Base(audioPath))
	if err != nil {
		return "", 0, fmt.Errorf("create form file: %w", err)
	}
	if _, err := io.Copy(part, f); err != nil {
		return "", 0, fmt.Errorf("copy audio data: %w", err)
	}

	if err := writer.WriteField("model", "whisper-1"); err != nil {
		return "", 0, fmt.Errorf("write model field: %w", err)
	}
	if err := writer.WriteField("language", language); err != nil {
		return "", 0, fmt.Errorf("write language field: %w", err)
	}
	if err := writer.Close(); err != nil {
		return "", 0, fmt.Errorf("close multipart writer: %w", err)
	}

	// Send request with a timeout to prevent indefinite hangs on external calls.
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, "POST", "https://api.openai.com/v1/audio/transcriptions", body)
	if err != nil {
		return "", 0, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+cfg.OpenAIAPIKey)
	req.Header.Set("Content-Type", writer.FormDataContentType())

	httpClient := &http.Client{Timeout: 120 * time.Second}
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", 0, fmt.Errorf("openai request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if err != nil {
			return "", 0, fmt.Errorf("openai returned status %d (failed to read body: %v)", resp.StatusCode, err)
		}
		return "", 0, fmt.Errorf("openai returned status %d: %s", resp.StatusCode, string(respBody))
	}

	var result openAITranscriptionResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", 0, fmt.Errorf("decode openai response: %w", err)
	}

	// Estimate duration from file size (same heuristic)
	durationSecs := float64(fi.Size()) / (16000 * 2)

	return result.Text, durationSecs, nil
}
