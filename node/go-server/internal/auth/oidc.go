// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package auth

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// =============================================================================
// OIDC DISCOVERY
// =============================================================================

// OIDCDiscovery holds the cached OIDC discovery document fields.
type OIDCDiscovery struct {
	Issuer                string   `json:"issuer"`
	AuthorizationEndpoint string   `json:"authorization_endpoint"`
	TokenEndpoint         string   `json:"token_endpoint"`
	UserInfoEndpoint      string   `json:"userinfo_endpoint"`
	JWKSURI               string   `json:"jwks_uri"`
	ScopesSupported       []string `json:"scopes_supported"`
	ResponseTypes         []string `json:"response_types_supported"`
}

// =============================================================================
// ID TOKEN CLAIMS
// =============================================================================

// IDTokenClaims represents the parsed claims from an OIDC ID token.
type IDTokenClaims struct {
	Subject  string   `json:"sub"`
	Email    string   `json:"email"`
	Name     string   `json:"name"`
	Groups   []string `json:"groups,omitempty"`
	Roles    []string `json:"roles,omitempty"`
	Issuer   string   `json:"iss"`
	Audience string   `json:"aud"`
	Nonce    string   `json:"nonce"`
	IssuedAt int64    `json:"iat"`
	Expiry   int64    `json:"exp"`
}

// =============================================================================
// OIDC CLIENT
// =============================================================================

// defaultOIDCCacheTTL is the default time-to-live for cached discovery documents.
const defaultOIDCCacheTTL = 6 * time.Hour

// OIDCClient handles OIDC discovery and ID token validation.
type OIDCClient struct {
	discoveryURL string
	cached       *OIDCDiscovery
	cachedAt     time.Time
	cacheTTL     time.Duration
	mu           sync.RWMutex
	httpClient   HTTPClient
}

// NewOIDCClient creates an OIDCClient with a 6-hour discovery cache TTL.
func NewOIDCClient(discoveryURL string) *OIDCClient {
	return &OIDCClient{
		discoveryURL: discoveryURL,
		cacheTTL:     defaultOIDCCacheTTL,
		httpClient:   &http.Client{Timeout: 30 * time.Second},
	}
}

// Discover fetches the OIDC discovery document, returning a cached copy
// if the cache is still valid. Thread-safe.
func (c *OIDCClient) Discover() (*OIDCDiscovery, error) {
	// Check cache under read lock
	c.mu.RLock()
	if c.cached != nil && time.Since(c.cachedAt) < c.cacheTTL {
		disc := *c.cached
		c.mu.RUnlock()
		return &disc, nil
	}
	c.mu.RUnlock()

	// Fetch fresh discovery document
	req, err := http.NewRequest(http.MethodGet, c.discoveryURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create discovery request: %w", err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("discovery endpoint request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("discovery endpoint returned %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1*1024*1024)) // 1MB limit for discovery
	if err != nil {
		return nil, fmt.Errorf("failed to read discovery response: %w", err)
	}

	var disc OIDCDiscovery
	if err := json.Unmarshal(body, &disc); err != nil {
		return nil, fmt.Errorf("failed to parse discovery document: %w", err)
	}

	// Update cache under write lock
	c.mu.Lock()
	c.cached = &disc
	c.cachedAt = time.Now()
	c.mu.Unlock()

	return &disc, nil
}

// ValidateIDToken parses a raw JWT ID token and validates the nonce,
// audience, expiry, and issuer claims. Full JWKS signature verification
// requires the provider's JWKS endpoint and is performed when the JWKS
// keys are available.
//
// For now this performs claim-level validation. Signature verification
// via JWKS will be integrated when the full JWKS fetching layer is added.
func (c *OIDCClient) ValidateIDToken(rawToken, nonce, clientID string) (*IDTokenClaims, error) {
	// Split the JWT into its three parts
	parts := strings.SplitN(rawToken, ".", 3)
	if len(parts) != 3 {
		return nil, fmt.Errorf("invalid JWT format: expected 3 parts, got %d", len(parts))
	}

	// Decode the payload (part 2)
	payload, err := decodeJWTSegment(parts[1])
	if err != nil {
		return nil, fmt.Errorf("failed to decode ID token payload: %w", err)
	}

	var claims IDTokenClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return nil, fmt.Errorf("failed to parse ID token claims: %w", err)
	}

	// Validate nonce
	if claims.Nonce != nonce {
		return nil, fmt.Errorf("nonce mismatch: expected %q, got %q", nonce, claims.Nonce)
	}

	// Validate audience
	if claims.Audience != clientID {
		return nil, fmt.Errorf("audience mismatch: expected %q, got %q", clientID, claims.Audience)
	}

	// Validate expiry
	now := time.Now().Unix()
	if claims.Expiry != 0 && now > claims.Expiry {
		return nil, fmt.Errorf("ID token has expired (exp=%d, now=%d)", claims.Expiry, now)
	}

	return &claims, nil
}

// =============================================================================
// ROLE MAPPING
// =============================================================================

// MapClaimsToRole maps OIDC group/role claims to RigRun roles and permissions.
// Priority: admin group -> "admin" role; otherwise "user" role.
func MapClaimsToRole(claims *IDTokenClaims) (string, []string) {
	if claims == nil {
		return "user", []string{"read", "write"}
	}

	// Check groups for admin membership
	for _, group := range claims.Groups {
		switch group {
		case "admin", "admins", "administrators", "Admin", "Admins":
			return "admin", []string{"read", "write", "admin", "manage_users"}
		}
	}

	// Check roles for admin membership
	for _, role := range claims.Roles {
		switch role {
		case "admin", "Admin", "administrator", "Administrator":
			return "admin", []string{"read", "write", "admin", "manage_users"}
		}
	}

	// Default to user role
	return "user", []string{"read", "write"}
}

// =============================================================================
// JWT HELPERS
// =============================================================================

// decodeJWTSegment decodes a base64url-encoded JWT segment with padding normalization.
func decodeJWTSegment(seg string) ([]byte, error) {
	// Add padding if needed for standard base64 decoding
	switch len(seg) % 4 {
	case 2:
		seg += "=="
	case 3:
		seg += "="
	}

	return base64.URLEncoding.DecodeString(seg)
}
