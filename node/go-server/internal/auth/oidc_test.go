// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package auth

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mockHTTPClient is a simple HTTP client mock for testing.
type mockHTTPClient struct {
	response *http.Response
	err      error
}

func (m *mockHTTPClient) Do(_ *http.Request) (*http.Response, error) {
	return m.response, m.err
}

// buildTestIDToken creates a minimal unsigned JWT with the given claims payload.
// Format: base64url(header).base64url(payload).base64url(signature)
func buildTestIDToken(claims IDTokenClaims) string {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	payloadBytes, _ := json.Marshal(claims)
	payload := base64.RawURLEncoding.EncodeToString(payloadBytes)
	sig := base64.RawURLEncoding.EncodeToString([]byte("test-signature"))
	return header + "." + payload + "." + sig
}

func TestOIDCDiscoveryParsing(t *testing.T) {	t.Parallel()

	discoveryJSON := `{
		"issuer": "https://idp.example.com",
		"authorization_endpoint": "https://idp.example.com/authorize",
		"token_endpoint": "https://idp.example.com/token",
		"userinfo_endpoint": "https://idp.example.com/userinfo",
		"jwks_uri": "https://idp.example.com/.well-known/jwks.json",
		"scopes_supported": ["openid", "profile", "email"],
		"response_types_supported": ["code", "id_token"]
	}`

	mock := &mockHTTPClient{
		response: &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(bytes.NewBufferString(discoveryJSON)),
		},
	}

	client := NewOIDCClient("https://idp.example.com/.well-known/openid-configuration")
	client.httpClient = mock

	disc, err := client.Discover()
	require.NoError(t, err)
	require.NotNil(t, disc)

	assert.Equal(t, "https://idp.example.com", disc.Issuer)
	assert.Equal(t, "https://idp.example.com/authorize", disc.AuthorizationEndpoint)
	assert.Equal(t, "https://idp.example.com/token", disc.TokenEndpoint)
	assert.Equal(t, "https://idp.example.com/userinfo", disc.UserInfoEndpoint)
	assert.Equal(t, "https://idp.example.com/.well-known/jwks.json", disc.JWKSURI)
	assert.Equal(t, []string{"openid", "profile", "email"}, disc.ScopesSupported)
	assert.Equal(t, []string{"code", "id_token"}, disc.ResponseTypes)
}

func TestClaimMapping(t *testing.T) {	t.Parallel()

	// Admin group -> admin role
	claims := &IDTokenClaims{
		Subject: "user123",
		Email:   "admin@example.com",
		Groups:  []string{"users", "admin"},
	}
	role, perms := MapClaimsToRole(claims)
	assert.Equal(t, "admin", role)
	assert.Contains(t, perms, "admin")
	assert.Contains(t, perms, "manage_users")
	assert.Contains(t, perms, "read")
	assert.Contains(t, perms, "write")

	// User group only -> user role
	claims = &IDTokenClaims{
		Subject: "user456",
		Email:   "user@example.com",
		Groups:  []string{"users", "developers"},
	}
	role, perms = MapClaimsToRole(claims)
	assert.Equal(t, "user", role)
	assert.Contains(t, perms, "read")
	assert.Contains(t, perms, "write")
	assert.NotContains(t, perms, "admin")

	// Admin via roles claim
	claims = &IDTokenClaims{
		Subject: "user789",
		Email:   "admin2@example.com",
		Roles:   []string{"administrator"},
	}
	role, perms = MapClaimsToRole(claims)
	assert.Equal(t, "admin", role)
	assert.Contains(t, perms, "admin")
}

func TestClaimMappingNoGroups(t *testing.T) {	t.Parallel()

	// No groups and no roles -> default to "user"
	claims := &IDTokenClaims{
		Subject: "user123",
		Email:   "basic@example.com",
	}
	role, perms := MapClaimsToRole(claims)
	assert.Equal(t, "user", role)
	assert.Equal(t, []string{"read", "write"}, perms)

	// Nil claims -> default to "user"
	role, perms = MapClaimsToRole(nil)
	assert.Equal(t, "user", role)
	assert.Equal(t, []string{"read", "write"}, perms)
}

func TestIDTokenExpiry(t *testing.T) {	t.Parallel()

	client := NewOIDCClient("https://idp.example.com/.well-known/openid-configuration")

	// Create an expired token
	expiredClaims := IDTokenClaims{
		Subject:  "user123",
		Email:    "user@example.com",
		Issuer:   "https://idp.example.com",
		Audience: "test-client-id",
		Nonce:    "test-nonce",
		IssuedAt: time.Now().Add(-2 * time.Hour).Unix(),
		Expiry:   time.Now().Add(-1 * time.Hour).Unix(), // expired 1 hour ago
	}
	expiredToken := buildTestIDToken(expiredClaims)

	claims, err := client.ValidateIDToken(expiredToken, "test-nonce", "test-client-id")
	assert.Nil(t, claims)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "expired")
}

func TestIDTokenNonceMismatch(t *testing.T) {	t.Parallel()

	client := NewOIDCClient("https://idp.example.com/.well-known/openid-configuration")

	tokenClaims := IDTokenClaims{
		Subject:  "user123",
		Email:    "user@example.com",
		Issuer:   "https://idp.example.com",
		Audience: "test-client-id",
		Nonce:    "correct-nonce",
		IssuedAt: time.Now().Unix(),
		Expiry:   time.Now().Add(1 * time.Hour).Unix(),
	}
	token := buildTestIDToken(tokenClaims)

	claims, err := client.ValidateIDToken(token, "wrong-nonce", "test-client-id")
	assert.Nil(t, claims)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "nonce mismatch")
}

func TestIDTokenAudienceMismatch(t *testing.T) {	t.Parallel()

	client := NewOIDCClient("https://idp.example.com/.well-known/openid-configuration")

	tokenClaims := IDTokenClaims{
		Subject:  "user123",
		Email:    "user@example.com",
		Issuer:   "https://idp.example.com",
		Audience: "correct-client-id",
		Nonce:    "test-nonce",
		IssuedAt: time.Now().Unix(),
		Expiry:   time.Now().Add(1 * time.Hour).Unix(),
	}
	token := buildTestIDToken(tokenClaims)

	claims, err := client.ValidateIDToken(token, "test-nonce", "wrong-client-id")
	assert.Nil(t, claims)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "audience mismatch")
}

func TestIDTokenValid(t *testing.T) {	t.Parallel()

	client := NewOIDCClient("https://idp.example.com/.well-known/openid-configuration")

	tokenClaims := IDTokenClaims{
		Subject:  "user123",
		Email:    "user@example.com",
		Name:     "Test User",
		Issuer:   "https://idp.example.com",
		Audience: "test-client-id",
		Nonce:    "test-nonce",
		IssuedAt: time.Now().Unix(),
		Expiry:   time.Now().Add(1 * time.Hour).Unix(),
		Groups:   []string{"users"},
	}
	token := buildTestIDToken(tokenClaims)

	claims, err := client.ValidateIDToken(token, "test-nonce", "test-client-id")
	require.NoError(t, err)
	require.NotNil(t, claims)

	assert.Equal(t, "user123", claims.Subject)
	assert.Equal(t, "user@example.com", claims.Email)
	assert.Equal(t, "Test User", claims.Name)
	assert.Equal(t, "https://idp.example.com", claims.Issuer)
	assert.Equal(t, []string{"users"}, claims.Groups)
}

func TestIDTokenInvalidFormat(t *testing.T) {	t.Parallel()

	client := NewOIDCClient("https://idp.example.com/.well-known/openid-configuration")

	// Not a JWT at all
	claims, err := client.ValidateIDToken("not-a-jwt", "nonce", "client-id")
	assert.Nil(t, claims)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid JWT format")

	// Only two parts
	claims, err = client.ValidateIDToken("part1.part2", "nonce", "client-id")
	assert.Nil(t, claims)
	assert.Error(t, err)
}

func TestOIDCDiscoveryCache(t *testing.T) {	t.Parallel()

	callCount := 0
	discoveryJSON := `{
		"issuer": "https://idp.example.com",
		"authorization_endpoint": "https://idp.example.com/authorize",
		"token_endpoint": "https://idp.example.com/token",
		"userinfo_endpoint": "https://idp.example.com/userinfo",
		"jwks_uri": "https://idp.example.com/.well-known/jwks.json"
	}`

	mock := &mockHTTPClient{
		response: &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(bytes.NewBufferString(discoveryJSON)),
		},
	}

	client := NewOIDCClient("https://idp.example.com/.well-known/openid-configuration")
	client.httpClient = &countingHTTPClient{
		inner:     mock,
		callCount: &callCount,
	}

	// First call should fetch
	disc1, err := client.Discover()
	require.NoError(t, err)
	assert.Equal(t, 1, callCount)

	// Second call should use cache
	disc2, err := client.Discover()
	require.NoError(t, err)
	assert.Equal(t, 1, callCount, "second call should use cache")

	assert.Equal(t, disc1.Issuer, disc2.Issuer)
}

// countingHTTPClient wraps an HTTPClient and counts calls.
type countingHTTPClient struct {
	inner     HTTPClient
	callCount *int
}

func (c *countingHTTPClient) Do(req *http.Request) (*http.Response, error) {
	*c.callCount++

	// We need to return a fresh body each time since the previous one is consumed
	discoveryJSON := `{
		"issuer": "https://idp.example.com",
		"authorization_endpoint": "https://idp.example.com/authorize",
		"token_endpoint": "https://idp.example.com/token",
		"userinfo_endpoint": "https://idp.example.com/userinfo",
		"jwks_uri": "https://idp.example.com/.well-known/jwks.json"
	}`
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(bytes.NewBufferString(discoveryJSON)),
	}, nil
}
