// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package httputil provides shared HTTP response helpers for RigRun services.
//
// These utilities were extracted from the monolithic server package so that
// independently deployed services can write consistent JSON, RFC 7807, and
// error responses without importing the server package.
package httputil

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// PaginatedResponse wraps a list with pagination metadata.
type PaginatedResponse struct {
	Items      interface{} `json:"items"`
	Total      int         `json:"total"`
	Page       int         `json:"page"`
	PerPage    int         `json:"per_page"`
	TotalPages int         `json:"total_pages"`
}

// WriteJSON writes a JSON response. Pre-marshals to catch encoding errors
// before writing the HTTP status code.
func WriteJSON(w http.ResponseWriter, status int, v interface{}) {
	data, err := json.Marshal(v)
	if err != nil {
		log.Printf("JSON_ENCODE_ERROR | status=%d err=%v", status, err)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte(`{"error":"internal encoding error"}`))
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	w.Write(data)
	w.Write([]byte("\n"))
}

// WriteError writes a JSON error response in OpenAI-compatible format.
func WriteError(w http.ResponseWriter, status int, message string) {
	WriteJSON(w, status, map[string]interface{}{
		"error": map[string]interface{}{
			"message": message,
			"type":    "invalid_request_error",
			"code":    status,
		},
	})
}

// WriteProblem writes an RFC 7807 problem response with correct Content-Type.
func WriteProblem(w http.ResponseWriter, p *ProblemDetails) {
	if p.TraceID == "" {
		p.TraceID = GenerateRequestID()
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(p.Status)
	if err := json.NewEncoder(w).Encode(p); err != nil {
		log.Printf("RESPONSE_ENCODE_ERROR | status=%d trace=%s err=%v", p.Status, p.TraceID, err)
	}
}

// ParseIntParam parses an integer query parameter with a default value.
// Values below 0 or above 10,000 are clamped for DoS protection.
func ParseIntParam(r *http.Request, name string, defaultVal int) int {
	str := r.URL.Query().Get(name)
	if str == "" {
		return defaultVal
	}

	val, err := strconv.Atoi(str)
	if err != nil {
		return defaultVal
	}

	if val < 0 {
		return defaultVal
	}
	const maxAllowed = 10000
	if val > maxAllowed {
		return maxAllowed
	}

	return val
}

// Clamp returns val clamped to [min, max].
func Clamp(val, min, max int) int {
	if val < min {
		return min
	}
	if val > max {
		return max
	}
	return val
}

// SanitizeLogValue strips newlines, carriage returns, and other control characters
// from a value before it is included in a log message, preventing log injection attacks.
func SanitizeLogValue(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r < 32 {
			return '_'
		}
		return r
	}, s)
}

// GenerateRequestID generates a unique request ID for tracing.
// Format: req_{hex}
func GenerateRequestID() string {
	bytes := make([]byte, 16)
	if _, err := rand.Read(bytes); err != nil {
		return "req_" + hex.EncodeToString([]byte(strconv.FormatInt(time.Now().UnixNano(), 16)))
	}
	return "req_" + hex.EncodeToString(bytes)
}
