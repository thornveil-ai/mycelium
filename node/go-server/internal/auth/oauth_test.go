// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package auth

import (
	"crypto/sha256"
	"encoding/base64"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testOAuthProvider returns a valid OAuthConfig for testing.
func testOAuthProvider() OAuthConfig {
	return OAuthConfig{
		ProviderID:   "test-idp",
		DisplayName:  "Test Identity Provider",
		ClientID:     "test-client-id",
		ClientSecret: "test-client-secret",
		AuthURL:      "https://idp.example.com/authorize",
		TokenURL:     "https://idp.example.com/token",
		UserInfoURL:  "https://idp.example.com/userinfo",
		JWKSURL:      "https://idp.example.com/.well-known/jwks.json",
		Scopes:       []string{"openid", "profile", "email"},
		RedirectURI:  "rigrun://auth/callback",
		DiscoveryURL: "https://idp.example.com/.well-known/openid-configuration",
	}
}

// newTestOAuthService creates an OAuthService with a JWTService for testing.
func newTestOAuthService(t *testing.T) *OAuthService {
	t.Helper()
	jwtSvc, err := NewJWTService(JWTConfig{
		Issuer:          "rigrun-test",
		AccessTokenTTL:  15 * time.Minute,
		RefreshTokenTTL: 24 * time.Hour,
	})
	require.NoError(t, err)

	return NewOAuthService(jwtSvc, nil, nil, nil)
}

func TestPKCEGeneration(t *testing.T) {	t.Parallel()

	codeVerifier, codeChallenge, err := GeneratePKCE()
	require.NoError(t, err)

	// RFC 7636: code_verifier must be between 43 and 128 characters
	assert.GreaterOrEqual(t, len(codeVerifier), 43, "code_verifier must be at least 43 characters")
	assert.LessOrEqual(t, len(codeVerifier), 128, "code_verifier must be at most 128 characters")

	// Verify that code_challenge is the base64url-encoded SHA-256 of the verifier
	hash := sha256.Sum256([]byte(codeVerifier))
	expectedChallenge := base64.RawURLEncoding.EncodeToString(hash[:])
	assert.Equal(t, expectedChallenge, codeChallenge, "code_challenge must be SHA-256 of verifier, base64url-encoded")

	// Verify no padding characters in base64url encoding
	assert.NotContains(t, codeVerifier, "=", "code_verifier must not contain padding")
	assert.NotContains(t, codeChallenge, "=", "code_challenge must not contain padding")

	// Verify uniqueness across multiple generations
	v2, c2, err := GeneratePKCE()
	require.NoError(t, err)
	assert.NotEqual(t, codeVerifier, v2, "PKCE verifiers must be unique")
	assert.NotEqual(t, codeChallenge, c2, "PKCE challenges must be unique")
}

func TestBeginAuthorize(t *testing.T) {	t.Parallel()

	svc := newTestOAuthService(t)

	provider := testOAuthProvider()
	require.NoError(t, svc.RegisterProvider(provider))

	resp, err := svc.BeginAuthorize("test-idp", "rigrun://auth/callback")
	require.NoError(t, err)
	require.NotNil(t, resp)

	// Parse the authorization URL
	parsedURL, err := url.Parse(resp.AuthURL)
	require.NoError(t, err)

	q := parsedURL.Query()

	// Verify all required parameters are present
	assert.Equal(t, "test-client-id", q.Get("client_id"))
	assert.Equal(t, "rigrun://auth/callback", q.Get("redirect_uri"))
	assert.Equal(t, resp.State, q.Get("state"))
	assert.Equal(t, "S256", q.Get("code_challenge_method"))
	assert.NotEmpty(t, q.Get("code_challenge"))
	assert.NotEmpty(t, q.Get("nonce"))
	assert.Equal(t, "code", q.Get("response_type"))
	assert.Equal(t, "openid profile email", q.Get("scope"))

	// Verify state is non-empty hex (64 chars = 32 bytes hex-encoded)
	assert.Len(t, resp.State, 64, "state should be 32 bytes hex-encoded")

	// Verify code_verifier is present and valid
	assert.GreaterOrEqual(t, len(resp.CodeVerifier), 43)

	// Verify code_challenge in URL matches SHA-256 of code_verifier
	hash := sha256.Sum256([]byte(resp.CodeVerifier))
	expectedChallenge := base64.RawURLEncoding.EncodeToString(hash[:])
	assert.Equal(t, expectedChallenge, q.Get("code_challenge"))
}

func TestBeginAuthorizeUnknownProvider(t *testing.T) {	t.Parallel()

	svc := newTestOAuthService(t)

	resp, err := svc.BeginAuthorize("nonexistent-provider", "rigrun://auth/callback")
	assert.Nil(t, resp)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "unknown OAuth provider")
}

func TestHandleCallbackInvalidState(t *testing.T) {	t.Parallel()

	svc := newTestOAuthService(t)

	result, err := svc.HandleCallback("invalid-state-token", "some-code")
	assert.Nil(t, result)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "unknown or expired OAuth state")
}

func TestRegisterProvider(t *testing.T) {	t.Parallel()

	svc := newTestOAuthService(t)

	provider := testOAuthProvider()
	err := svc.RegisterProvider(provider)
	require.NoError(t, err)

	// Verify provider is retrievable via GetProviders
	providers := svc.GetProviders()
	require.Len(t, providers, 1)
	assert.Equal(t, "test-idp", providers[0].ProviderID)
	assert.Equal(t, "Test Identity Provider", providers[0].DisplayName)
}

func TestRegisterProviderDuplicate(t *testing.T) {	t.Parallel()

	svc := newTestOAuthService(t)

	provider := testOAuthProvider()
	require.NoError(t, svc.RegisterProvider(provider))

	// Registering the same provider ID again should fail
	err := svc.RegisterProvider(provider)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "already registered")
}

func TestRegisterProviderValidation(t *testing.T) {	t.Parallel()

	svc := newTestOAuthService(t)

	// Empty provider ID
	err := svc.RegisterProvider(OAuthConfig{})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "provider ID is required")

	// Missing client ID
	err = svc.RegisterProvider(OAuthConfig{ProviderID: "test"})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "client ID is required")

	// Missing auth URL
	err = svc.RegisterProvider(OAuthConfig{ProviderID: "test", ClientID: "cid"})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "auth URL is required")

	// Missing token URL
	err = svc.RegisterProvider(OAuthConfig{ProviderID: "test", ClientID: "cid", AuthURL: "https://auth"})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "token URL is required")
}

func TestGetProviders(t *testing.T) {	t.Parallel()

	svc := newTestOAuthService(t)

	// Register two providers
	p1 := testOAuthProvider()
	p1.ProviderID = "azure-ad"
	p1.DisplayName = "Azure AD"
	p1.ClientSecret = "super-secret-1"
	require.NoError(t, svc.RegisterProvider(p1))

	p2 := testOAuthProvider()
	p2.ProviderID = "okta"
	p2.DisplayName = "Okta"
	p2.ClientSecret = "super-secret-2"
	require.NoError(t, svc.RegisterProvider(p2))

	providers := svc.GetProviders()
	assert.Len(t, providers, 2)

	// Verify no secrets are exposed in the response
	for _, p := range providers {
		// OAuthProviderInfo does not have a ClientSecret field,
		// so secrets cannot leak through this API.
		assert.NotEmpty(t, p.ProviderID)
		assert.NotEmpty(t, p.DisplayName)
		assert.NotEmpty(t, p.AuthURL)
	}
}

func TestStateExpiry(t *testing.T) {	t.Parallel()

	svc := newTestOAuthService(t)

	provider := testOAuthProvider()
	require.NoError(t, svc.RegisterProvider(provider))

	resp, err := svc.BeginAuthorize("test-idp", "rigrun://auth/callback")
	require.NoError(t, err)

	// Manually expire the state by replacing it with an expired entry
	val, ok := svc.pendingFlows.Load(resp.State)
	require.True(t, ok)
	oauthState := val.(*OAuthState)
	oauthState.ExpiresAt = time.Now().Add(-1 * time.Minute) // expired 1 minute ago
	svc.pendingFlows.Store(resp.State, oauthState)

	// Attempting to use the expired state should fail
	result, err := svc.HandleCallback(resp.State, "some-code")
	assert.Nil(t, result)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "expired")
}

func TestBeginAuthorizeDefaultRedirectURI(t *testing.T) {	t.Parallel()

	svc := newTestOAuthService(t)

	provider := testOAuthProvider()
	provider.RedirectURI = "rigrun://auth/default-callback"
	require.NoError(t, svc.RegisterProvider(provider))

	// Pass empty redirectURI to use provider default
	resp, err := svc.BeginAuthorize("test-idp", "")
	require.NoError(t, err)

	parsedURL, err := url.Parse(resp.AuthURL)
	require.NoError(t, err)
	assert.Equal(t, "rigrun://auth/default-callback", parsedURL.Query().Get("redirect_uri"))
}

func TestBeginAuthorizeDefaultScopes(t *testing.T) {	t.Parallel()

	svc := newTestOAuthService(t)

	provider := testOAuthProvider()
	provider.Scopes = nil // no scopes specified
	require.NoError(t, svc.RegisterProvider(provider))

	resp, err := svc.BeginAuthorize("test-idp", "rigrun://auth/callback")
	require.NoError(t, err)

	parsedURL, err := url.Parse(resp.AuthURL)
	require.NoError(t, err)

	scope := parsedURL.Query().Get("scope")
	assert.True(t, strings.Contains(scope, "openid"), "default scopes should include openid")
	assert.True(t, strings.Contains(scope, "profile"), "default scopes should include profile")
	assert.True(t, strings.Contains(scope, "email"), "default scopes should include email")
}

func TestHandleCallbackEmptyParams(t *testing.T) {	t.Parallel()

	svc := newTestOAuthService(t)

	// Empty state
	result, err := svc.HandleCallback("", "code")
	assert.Nil(t, result)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "state parameter is required")

	// Empty code
	result, err = svc.HandleCallback("state", "")
	assert.Nil(t, result)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "authorization code is required")
}
