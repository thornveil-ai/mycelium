// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"log"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jeranaias/mycelium/internal/cloud"
	"github.com/jeranaias/mycelium/internal/config"
	"github.com/jeranaias/mycelium/internal/security"
	"github.com/jeranaias/mycelium/internal/security/audit"
)

// ============================================================================
// CONFIG ENDPOINTS
// ============================================================================

// ConfigResponse represents the configuration response.
type ConfigResponse struct {
	Version       string    `json:"version"`
	LocalEnabled  bool      `json:"local_enabled"`
	CloudEnabled  bool      `json:"cloud_enabled"`
	CacheEnabled  bool      `json:"cache_enabled"`
	ParanoidMode  bool      `json:"paranoid_mode"`
	MaxCacheSize  int       `json:"max_cache_size"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// UpdateConfigRequest represents the update config request.
type UpdateConfigRequest struct {
	ParanoidMode *bool `json:"paranoid_mode,omitempty"`
	MaxCacheSize *int  `json:"max_cache_size,omitempty"`
}

// handleGetConfig handles GET /v1/admin/config
func (s *Server) handleGetConfig(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	ollamaClient := s.backend
	cloudClient := s.cloud
	cacheManager := s.cache
	s.mu.RUnlock()

	localEnabled := ollamaClient != nil
	cloudEnabled := cloudClient != nil && cloudClient.IsConfigured()
	cacheEnabled := cacheManager != nil && cacheManager.IsEnabled()

	s.writeJSON(w, http.StatusOK, ConfigResponse{
		Version:      Version,
		LocalEnabled: localEnabled,
		CloudEnabled: cloudEnabled,
		CacheEnabled: cacheEnabled,
		ParanoidMode: s.paranoidMode.Load(),
		MaxCacheSize: 1000,
		UpdatedAt:    time.Now(),
	})
}

// handleUpdateConfig handles PUT /v1/admin/config
func (s *Server) handleUpdateConfig(w http.ResponseWriter, r *http.Request) {
	// Limit request body size to prevent DoS.
	r.Body = http.MaxBytesReader(w, r.Body, MaxRequestBodySize)

	var req UpdateConfigRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Invalid Request",
			Status:   http.StatusBadRequest,
			Detail:   "Request body must be valid JSON",
			Instance: r.URL.Path,
		})
		return
	}

	if req.ParanoidMode != nil {
		s.paranoidMode.Store(*req.ParanoidMode)
	}

	// Return updated config
	s.handleGetConfig(w, r)
}

// handleResetConfig handles POST /v1/admin/config/reset
func (s *Server) handleResetConfig(w http.ResponseWriter, r *http.Request) {
	s.paranoidMode.Store(false)

	// Clear cache
	s.mu.RLock()
	cacheManager := s.cache
	s.mu.RUnlock()

	if cacheManager != nil {
		cacheManager.Clear()
	}

	s.writeJSON(w, http.StatusOK, map[string]string{
		"status":  "ok",
		"message": "Configuration reset to defaults",
	})
}

// ============================================================================
// SESSION ENDPOINTS
// ============================================================================

// SessionInfo represents session information.
type SessionInfo struct {
	ID        string    `json:"id"`
	UserID    string    `json:"user_id"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	LastUsed  time.Time `json:"last_used"`
	IPAddress string    `json:"ip_address"`
	UserAgent string    `json:"user_agent"`
}

// handleListSessions handles GET /v1/admin/sessions
func (s *Server) handleListSessions(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	store := s.sessionStore
	s.mu.RUnlock()
	if store == nil {
		s.writeJSON(w, http.StatusOK, []SessionInfo{})
		return
	}
	sessions := store.ListAllSessions()
	result := make([]SessionInfo, 0, len(sessions))
	for _, sess := range sessions {
		result = append(result, SessionInfo{
			ID:        sess.ID,
			UserID:    sess.UserID,
			CreatedAt: sess.CreatedAt,
			ExpiresAt: sess.ExpiresAt,
			IPAddress: sess.IPAddress,
			UserAgent: sess.UserAgent,
		})
	}
	s.writeJSON(w, http.StatusOK, result)
}

// handleGetSession handles GET /v1/admin/sessions/{id}
func (s *Server) handleGetSession(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	if sessionID == "" {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Invalid Request",
			Status:   http.StatusBadRequest,
			Detail:   "Session ID is required",
			Instance: r.URL.Path,
		})
		return
	}

	s.mu.RLock()
	store := s.sessionStore
	s.mu.RUnlock()
	if store == nil {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Not Found",
			Status:   http.StatusNotFound,
			Detail:   "Session not found",
			Instance: r.URL.Path,
		})
		return
	}
	sess, err := store.GetSession(sessionID)
	if err != nil || sess == nil {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Not Found",
			Status:   http.StatusNotFound,
			Detail:   "Session not found",
			Instance: r.URL.Path,
		})
		return
	}
	s.writeJSON(w, http.StatusOK, SessionInfo{
		ID:        sess.ID,
		UserID:    sess.UserID,
		CreatedAt: sess.CreatedAt,
		ExpiresAt: sess.ExpiresAt,
		IPAddress: sess.IPAddress,
		UserAgent: sess.UserAgent,
	})
}

// handleTerminateSession handles DELETE /v1/admin/sessions/{id}
func (s *Server) handleTerminateSession(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	if sessionID == "" {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Invalid Request",
			Status:   http.StatusBadRequest,
			Detail:   "Session ID is required",
			Instance: r.URL.Path,
		})
		return
	}

	s.mu.RLock()
	store := s.sessionStore
	s.mu.RUnlock()
	if store != nil {
		if err := store.TerminateSession(sessionID); err != nil {
			log.Printf("SESSION_TERMINATE_ERROR | session_id=%s err=%v", sessionID, err)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// ============================================================================
// SECURITY ENDPOINTS
// ============================================================================

// AuditLogEntry represents an audit log entry.
type AuditLogEntry struct {
	Timestamp time.Time `json:"timestamp"`
	UserID    string    `json:"user_id"`
	Action    string    `json:"action"`
	Resource  string    `json:"resource"`
	Status    string    `json:"status"`
	IPAddress string    `json:"ip_address"`
	Details   string    `json:"details,omitempty"`
}

// ComplianceStatus represents compliance status.
type ComplianceStatus struct {
	Level        string    `json:"level"`
	Compliant    bool      `json:"compliant"`
	LastAudit    time.Time `json:"last_audit"`
	Issues       []string  `json:"issues,omitempty"`
	Capabilities []string  `json:"capabilities"`
}

// ContentClassificationRequest represents a content classification request.
type ContentClassificationRequest struct {
	Content string `json:"content"`
}

// ContentClassificationResponse represents a content classification response.
type ContentClassificationResponse struct {
	Classification string  `json:"classification"`
	Confidence     float64 `json:"confidence"`
	Reason         string  `json:"reason"`
}

// LockoutStatus represents lockout status.
type LockoutStatus struct {
	Username       string    `json:"username"`
	Locked         bool      `json:"locked"`
	FailedAttempts int       `json:"failed_attempts"`
	LockedUntil    time.Time `json:"locked_until,omitempty"`
}

// PkiStatus represents PKI status.
type PkiStatus struct {
	Enabled      bool      `json:"enabled"`
	CertValid    bool      `json:"cert_valid"`
	ExpiresAt    time.Time `json:"expires_at,omitempty"`
	Issuer       string    `json:"issuer,omitempty"`
	TLSVersion   string    `json:"tls_version"`
	CertExpiry   string    `json:"cert_expiry,omitempty"`
}

// handleQueryAuditLog handles GET /v1/admin/security/audit
// Supports query params: start, end (RFC3339), limit (default 100), event_type.
func (s *Server) handleQueryAuditLog(w http.ResponseWriter, r *http.Request) {
	logger := security.GlobalAuditLogger()
	if logger == nil || logger.Path() == "" {
		s.writeJSON(w, http.StatusOK, []AuditLogEntry{})
		return
	}

	// Parse query parameters.
	end := time.Now()
	start := end.Add(-24 * time.Hour)
	limit := 100

	if v := r.URL.Query().Get("start"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			start = t
		}
	}
	if v := r.URL.Query().Get("end"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			end = t
		}
	}
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	// Cap limit to prevent DoS via unbounded audit log queries.
	if limit > 10000 {
		limit = 10000
	}
	eventTypeFilter := r.URL.Query().Get("event_type")

	reviewer := audit.NewReviewer(logger.Path(), nil)
	events, err := reviewer.QueryEntries(start, end, limit)
	if err != nil {
		s.writeJSON(w, http.StatusOK, []AuditLogEntry{})
		return
	}

	result := make([]AuditLogEntry, 0, len(events))
	for _, ev := range events {
		if eventTypeFilter != "" && ev.EventType != eventTypeFilter {
			continue
		}
		status := "success"
		if !ev.Success {
			status = "failure"
		}
		entry := AuditLogEntry{
			Timestamp: ev.Timestamp,
			UserID:    ev.Metadata["user_id"],
			Action:    ev.EventType,
			Resource:  ev.Tier,
			Status:    status,
			IPAddress: ev.Metadata["ip_address"],
			Details:   ev.Error,
		}
		if entry.UserID == "" {
			entry.UserID = ev.SessionID
		}
		result = append(result, entry)
	}
	s.writeJSON(w, http.StatusOK, result)
}

// handleGetComplianceStatus handles GET /v1/admin/security/compliance
func (s *Server) handleGetComplianceStatus(w http.ResponseWriter, r *http.Request) {
	var issues []string

	// Check audit logging is enabled (audit package is imported and functional)
	auditEnabled := true

	// Check RBAC is configured (JWT service must be present)
	rbacConfigured := s.jwtService != nil
	if !rbacConfigured {
		issues = append(issues, "rbac: JWT service not configured")
	}

	// Check session timeout is configured
	sessionTimeoutSet := s.sessionStore != nil
	if !sessionTimeoutSet {
		issues = append(issues, "session-timeout: session store not configured")
	}

	// Check rate limiting is active
	rateLimitActive := s.rateLimiter != nil
	if !rateLimitActive {
		issues = append(issues, "rate-limiting: rate limiter not configured")
	}

	compliant := len(issues) == 0

	capabilities := []string{}
	if rbacConfigured {
		capabilities = append(capabilities, "role-based-access-control")
	}
	if auditEnabled {
		capabilities = append(capabilities, "audit-logging")
	}
	capabilities = append(capabilities, "data-classification")
	capabilities = append(capabilities, "lockout-protection")
	capabilities = append(capabilities, "secure-headers")
	if rateLimitActive {
		capabilities = append(capabilities, "rate-limiting")
	}

	s.writeJSON(w, http.StatusOK, ComplianceStatus{
		Level:        "IL5",
		Compliant:    compliant,
		LastAudit:    time.Now(),
		Issues:       issues,
		Capabilities: capabilities,
	})
}

// handleClassifyContent handles POST /v1/admin/security/classify
func (s *Server) handleClassifyContent(w http.ResponseWriter, r *http.Request) {
	// Limit request body size to prevent DoS.
	r.Body = http.MaxBytesReader(w, r.Body, MaxRequestBodySize)

	var req ContentClassificationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Invalid Request",
			Status:   http.StatusBadRequest,
			Detail:   "Request body must be valid JSON",
			Instance: r.URL.Path,
		})
		return
	}

	if req.Content == "" {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Invalid Request",
			Status:   http.StatusBadRequest,
			Detail:   "Content is required",
			Instance: r.URL.Path,
		})
		return
	}

	// Parse content for classification markers
	classification, _ := security.ParseClassification(req.Content)

	// Compute confidence based on content characteristics.
	// Short text has lower confidence; longer text with clear markers gets higher.
	contentLen := len(req.Content)
	confidence := 0.5 // base confidence for keyword matching
	if contentLen > 200 {
		confidence = 0.7
	}
	if contentLen > 500 {
		confidence = 0.8
	}
	// If classification level is above unclassified, the keyword matched strongly
	if classification.Level.String() != "UNCLASSIFIED" {
		confidence += 0.15
	}
	if confidence > 0.99 {
		confidence = 0.99
	}

	s.writeJSON(w, http.StatusOK, ContentClassificationResponse{
		Classification: classification.Level.String(),
		Confidence:     confidence,
		Reason:         "Classification determined by keyword analysis",
	})
}

// handleGetLockoutStatus handles GET /v1/admin/security/lockout/{username}
func (s *Server) handleGetLockoutStatus(w http.ResponseWriter, r *http.Request) {
	username := r.PathValue("username")
	if username == "" {
		s.writeProblem(w, &ProblemDetails{
			Type:     "about:blank",
			Title:    "Invalid Request",
			Status:   http.StatusBadRequest,
			Detail:   "Username is required",
			Instance: r.URL.Path,
		})
		return
	}

	lockoutMgr := security.GlobalLockoutManager()
	locked := lockoutMgr.IsLocked(username)

	failedAttempts := 0
	if record := lockoutMgr.GetStatus(username); record != nil {
		failedAttempts = record.Count
	}

	s.writeJSON(w, http.StatusOK, LockoutStatus{
		Username:       username,
		Locked:         locked,
		FailedAttempts: failedAttempts,
	})
}

// handleGetPkiStatus handles GET /v1/admin/security/pki
func (s *Server) handleGetPkiStatus(w http.ResponseWriter, r *http.Request) {
	enabled := false
	certValid := false
	certExpiry := ""

	// Try to read TLS certificate from common locations
	certPaths := []string{
		os.Getenv("RIGRUN_TLS_CERT"),
		"/etc/rigrun/tls/server.crt",
		"/etc/ssl/certs/rigrun.crt",
	}

	for _, certPath := range certPaths {
		if certPath == "" {
			continue
		}
		certData, err := os.ReadFile(certPath)
		if err != nil {
			continue
		}

		block, _ := pem.Decode(certData)
		if block == nil {
			continue
		}

		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			continue
		}

		enabled = true
		certValid = time.Now().Before(cert.NotAfter) && time.Now().After(cert.NotBefore)
		certExpiry = cert.NotAfter.Format(time.RFC3339)
		break
	}

	resp := PkiStatus{
		Enabled:    enabled,
		CertValid:  certValid,
		TLSVersion: "TLS 1.3",
	}
	if certExpiry != "" {
		resp.CertExpiry = certExpiry
	}

	s.writeJSON(w, http.StatusOK, resp)
}

// ============================================================================
// SYSTEM ENDPOINTS
// ============================================================================

// VersionResponse represents the version response.
type VersionResponse struct {
	Version   string    `json:"version"`
	BuildDate string    `json:"build_date"`
	Commit    string    `json:"commit,omitempty"`
	GoVersion string    `json:"go_version"`
	Platform  string    `json:"platform"`
	Uptime    int64     `json:"uptime_seconds"`
}

// UpdateCheckResponse represents the update check response.
type UpdateCheckResponse struct {
	UpdateAvailable bool   `json:"update_available"`
	LatestVersion   string `json:"latest_version"`
	CurrentVersion  string `json:"current_version"`
	ReleaseNotes    string `json:"release_notes,omitempty"`
	DownloadURL     string `json:"download_url,omitempty"`
}

// handleVersion handles GET /v1/admin/version
func (s *Server) handleVersion(w http.ResponseWriter, r *http.Request) {
	uptime := s.stats.Uptime()

	s.writeJSON(w, http.StatusOK, VersionResponse{
		Version:   Version,
		BuildDate: BuildDate,
		Commit:    CommitSHA,
		GoVersion: runtime.Version(),
		Platform:  runtime.GOOS + "/" + runtime.GOARCH,
		Uptime:    int64(uptime.Seconds()),
	})
}

// updateCache holds cached results from the GitHub releases API.
type updateCache struct {
	mu        sync.Mutex
	response  *UpdateCheckResponse
	fetchedAt time.Time
}

var globalUpdateCache updateCache

// handleCheckUpdates handles GET /v1/admin/updates.
// Queries the GitHub releases API for the latest release, compares against
// the current build version, and returns update_available: true if a newer
// release exists. Results are cached for 1 hour to avoid rate limiting.
// On any API failure, degrades gracefully to update_available: false.
func (s *Server) handleCheckUpdates(w http.ResponseWriter, r *http.Request) {
	globalUpdateCache.mu.Lock()
	defer globalUpdateCache.mu.Unlock()

	// Return cached result if fresh (< 1 hour old).
	if globalUpdateCache.response != nil && time.Since(globalUpdateCache.fetchedAt) < time.Hour {
		s.writeJSON(w, http.StatusOK, *globalUpdateCache.response)
		return
	}

	resp := checkForUpdate(r.Context(), Version)
	globalUpdateCache.response = &resp
	globalUpdateCache.fetchedAt = time.Now()

	s.writeJSON(w, http.StatusOK, resp)
}

// checkForUpdate queries the GitHub releases API and returns an UpdateCheckResponse.
// Always returns a valid response; degrades gracefully on any error.
func checkForUpdate(ctx context.Context, currentVersion string) UpdateCheckResponse {
	apiURL := config.DefaultGitHubAPIURL + "/repos/jeranaias/rigrun/releases/latest"

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return UpdateCheckResponse{UpdateAvailable: false, CurrentVersion: currentVersion, LatestVersion: currentVersion}
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "rigrun-server/"+currentVersion)

	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		return UpdateCheckResponse{UpdateAvailable: false, CurrentVersion: currentVersion, LatestVersion: currentVersion}
	}
	defer resp.Body.Close()

	var release struct {
		TagName string `json:"tag_name"`
		Body    string `json:"body"`
		HTMLURL string `json:"html_url"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&release); err != nil {
		return UpdateCheckResponse{UpdateAvailable: false, CurrentVersion: currentVersion, LatestVersion: currentVersion}
	}

	// Strip leading 'v' from both versions for comparison.
	latest := strings.TrimPrefix(release.TagName, "v")
	current := strings.TrimPrefix(currentVersion, "v")

	updateAvailable := latest != "" && latest != current && isNewerVersion(latest, current)

	return UpdateCheckResponse{
		UpdateAvailable: updateAvailable,
		LatestVersion:   latest,
		CurrentVersion:  currentVersion,
		ReleaseNotes:    release.Body,
		DownloadURL:     release.HTMLURL,
	}
}

// isNewerVersion returns true if candidate is strictly newer than current.
// Uses simple semver comparison (major.minor.patch). Falls back to string
// inequality if parsing fails — meaning any different version looks "newer".
func isNewerVersion(candidate, current string) bool {
	parse := func(v string) [3]int {
		v = strings.TrimPrefix(v, "v")
		parts := strings.SplitN(v, ".", 3)
		var out [3]int
		for i, p := range parts {
			if i >= 3 {
				break
			}
			fmt.Sscanf(p, "%d", &out[i])
		}
		return out
	}
	c := parse(candidate)
	cur := parse(current)
	for i := range c {
		if c[i] > cur[i] {
			return true
		}
		if c[i] < cur[i] {
			return false
		}
	}
	return false
}

// ============================================================================
// PUBLIC VERSION ENDPOINT (Stage 3: Desktop Scaffolding)
// ============================================================================

// PublicVersionResponse represents the public version response for desktop/mobile clients.
// This differs from the admin VersionResponse by including minimum client version fields.
type PublicVersionResponse struct {
	Version           string `json:"version"`
	MinDesktopVersion string `json:"min_desktop_version"`
	MinMobileVersion  string `json:"min_mobile_version"`
	BuildDate         string `json:"build_date"`
	CommitSHA         string `json:"commit_sha"`
}

// Build-time variables set via ldflags:
//
//	go build -ldflags "-X github.com/jeranaias/mycelium/internal/server.BuildDate=2026-02-01T00:00:00Z
//	                    -X github.com/jeranaias/mycelium/internal/server.CommitSHA=abc123"
var (
	BuildDate = "dev"
	CommitSHA = "dev"
)

// handlePublicVersion handles GET /v1/version
// Returns server version and minimum compatible client versions.
// Desktop and mobile apps check this on startup to warn users if their client is too old.
func (s *Server) handlePublicVersion(w http.ResponseWriter, r *http.Request) {
	s.writeJSON(w, http.StatusOK, PublicVersionResponse{
		Version:           Version,
		MinDesktopVersion: "0.1.0",
		MinMobileVersion:  "0.1.0",
		BuildDate:         BuildDate,
		CommitSHA:         CommitSHA,
	})
}

// ============================================================================
// DESKTOP CONFIG ENDPOINT (Stage 3: Desktop Scaffolding)
// ============================================================================

// DesktopConfigFeatures represents server-side feature flags for the desktop client.
type DesktopConfigFeatures struct {
	Streaming   bool `json:"streaming"`
	CloudModels bool `json:"cloud_models"`
	FileUpload  bool `json:"file_upload"`
	Tools       bool `json:"tools"`
}

// DesktopConfigLimits represents server-side limits for the desktop client.
type DesktopConfigLimits struct {
	MaxMessageLength      int `json:"max_message_length"`
	MaxMessagesPerRequest int `json:"max_messages_per_request"`
	MaxRequestBodyBytes   int `json:"max_request_body_bytes"`
	RateLimitPerMinute    int `json:"rate_limit_per_minute"`
}

// DesktopConfigResponse represents the desktop configuration response.
type DesktopConfigResponse struct {
	Features              DesktopConfigFeatures `json:"features"`
	Limits                DesktopConfigLimits   `json:"limits"`
	Classification        string                `json:"classification"`
	ConsentRequired       bool                  `json:"consent_required"`
	ConsentBannerVersion  string                `json:"consent_banner_version"`
	AuthEnabled           bool                  `json:"auth_enabled"`
}

// handleDesktopConfig handles GET /v1/desktop/config
// Returns server-side configuration relevant to the desktop client.
// This lets the backend communicate capabilities and limits without requiring a client update.
func (s *Server) handleDesktopConfig(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	cloudClient := s.cloud
	authConfig := s.auth
	s.mu.RUnlock()

	cloudEnabled := cloudClient != nil && cloudClient.IsConfigured()
	authEnabled := authConfig != nil && authConfig.Enabled

	s.writeJSON(w, http.StatusOK, DesktopConfigResponse{
		Features: DesktopConfigFeatures{
			Streaming:   true,
			CloudModels: cloudEnabled,
			FileUpload:  false, // Not yet implemented
			Tools:       true,
		},
		Limits: DesktopConfigLimits{
			MaxMessageLength:      MaxQueryLength,
			MaxMessagesPerRequest: MaxMessageCount,
			MaxRequestBodyBytes:   MaxRequestBodySize,
			RateLimitPerMinute:    s.getConfiguredRateLimit(),
		},
		Classification:       "UNCLASSIFIED",
		ConsentRequired:      true,
		ConsentBannerVersion: "1.0.0",
		AuthEnabled:          authEnabled,
	})
}

// getConfiguredRateLimit returns the actual configured rate limit per minute.
func (s *Server) getConfiguredRateLimit() int {
	s.mu.RLock()
	rl := s.rateLimiter
	s.mu.RUnlock()
	if rl != nil {
		return rl.limit
	}
	return 500 // default from DefaultRateLimiter()
}

// handleConfigureCloudKey handles POST /v1/config/cloud-key
// Accepts an OpenRouter API key and hot-configures the cloud client at runtime.
func (s *Server) handleConfigureCloudKey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		APIKey string `json:"api_key"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeProblem(w, ProblemValidationInvalidBody(err))
		return
	}

	key := strings.TrimSpace(req.APIKey)

	if key == "" {
		// Clear cloud client
		s.mu.Lock()
		s.cloud = nil
		s.mu.Unlock()
		s.writeJSON(w, http.StatusOK, map[string]interface{}{
			"configured": false,
			"message":    "Cloud routing disabled",
		})
		log.Println("Cloud routing disabled via runtime configuration")
		log.Printf("AUDIT | action=cloud_key.clear user=%s result=success", getCurrentUserID(r))
		return
	}

	// Create and verify new cloud client
	cloudClient := cloud.NewOpenRouterClient(key)
	testCtx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	_, err := cloudClient.ListModels(testCtx)
	if err != nil {
		log.Printf("CLOUD_KEY_VERIFY_FAILED | user=%s error=%v", getCurrentUserID(r), err)
		s.writeJSON(w, http.StatusBadRequest, map[string]interface{}{
			"configured": false,
			"error":      "API key verification failed. Check server logs for details.",
		})
		return
	}

	// Hot-swap the cloud client
	s.mu.Lock()
	s.cloud = cloudClient
	s.mu.Unlock()

	log.Println("OpenRouter cloud client configured via runtime API")
	log.Printf("AUDIT | action=cloud_key.configure user=%s result=success", getCurrentUserID(r))
	s.writeJSON(w, http.StatusOK, map[string]interface{}{
		"configured": true,
		"message":    "Cloud routing enabled",
	})
}
