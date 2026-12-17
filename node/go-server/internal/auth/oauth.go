// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package auth

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// =============================================================================
// OAUTH CONFIGURATION
// =============================================================================

// OAuthConfig holds OAuth 2.0 provider configuration.
type OAuthConfig struct {
	// ProviderID is the unique identifier for this provider (e.g., "azure-ad", "okta").
	ProviderID string

	// DisplayName is the human-readable name shown in the UI.
	DisplayName string

	// ClientID is the OAuth 2.0 client identifier.
	ClientID string

	// ClientSecret is the OAuth 2.0 client secret. May be empty for public clients.
	ClientSecret string

	// AuthURL is the authorization endpoint URL.
	AuthURL string

	// TokenURL is the token exchange endpoint URL.
	TokenURL string

	// UserInfoURL is the OIDC userinfo endpoint URL.
	UserInfoURL string

	// JWKSURL is the JSON Web Key Set endpoint URL.
	JWKSURL string

	// Scopes is the list of OAuth scopes to request. Defaults to ["openid", "profile", "email"].
	Scopes []string

	// RedirectURI is the default redirect URI for this provider.
	RedirectURI string

	// DiscoveryURL is the OIDC discovery endpoint (/.well-known/openid-configuration).
	DiscoveryURL string
}

// =============================================================================
// OAUTH STATE TRACKING
// =============================================================================

// OAuthState tracks an in-progress OAuth authorization flow.
type OAuthState struct {
	// State is the CSRF token (random 32 bytes, hex-encoded).
	State string

	// CodeVerifier is the PKCE code verifier (random 32 bytes, base64url-encoded).
	CodeVerifier string

	// CodeChallenge is the SHA-256 hash of CodeVerifier, base64url-encoded.
	CodeChallenge string

	// ProviderID identifies which OAuth provider this flow is for.
	ProviderID string

	// RedirectURI is the redirect URI for this specific flow.
	RedirectURI string

	// CreatedAt is when this flow was initiated.
	CreatedAt time.Time

	// ExpiresAt is when this flow expires (10 minutes after creation).
	ExpiresAt time.Time

	// Nonce is the OIDC nonce for ID token validation.
	Nonce string
}

// =============================================================================
// RESPONSE TYPES
// =============================================================================

// OAuthProviderInfo is the public-facing provider metadata (no secrets).
type OAuthProviderInfo struct {
	ProviderID  string `json:"provider_id"`
	DisplayName string `json:"display_name"`
	AuthURL     string `json:"auth_url"`
}

// OAuthAuthorizeResponse is returned by BeginAuthorize with everything the
// client needs to redirect the user and complete the callback.
type OAuthAuthorizeResponse struct {
	AuthURL      string `json:"auth_url"`
	State        string `json:"state"`
	CodeVerifier string `json:"code_verifier"`
}

// OAuthTokenResult is returned after a successful code exchange.
type OAuthTokenResult struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
	UserID       string `json:"user_id"`
	Email        string `json:"email"`
}

// =============================================================================
// OAUTH SERVICE
// =============================================================================

// oauthStateFlowTTL is the maximum lifetime for an OAuth authorization flow.
const oauthStateFlowTTL = 10 * time.Minute

// JWKSKeyCache caches JSON Web Key Sets fetched from OIDC providers.
type JWKSKeyCache struct {
	keys     map[string]*JWKSKey // keyed by kid
	fetchedAt time.Time
	mu        sync.RWMutex
}

// JWKSKey represents a single key from a JWKS endpoint.
type JWKSKey struct {
	Kty string `json:"kty"` // Key type: "RSA" or "EC"
	Kid string `json:"kid"` // Key ID
	Use string `json:"use"` // "sig"
	Alg string `json:"alg"` // "RS256", "ES256", etc.

	// RSA key fields
	N string `json:"n,omitempty"` // Modulus (base64url)
	E string `json:"e,omitempty"` // Exponent (base64url)

	// EC key fields
	Crv string `json:"crv,omitempty"` // Curve: "P-256", "P-384"
	X   string `json:"x,omitempty"`   // X coordinate (base64url)
	Y   string `json:"y,omitempty"`   // Y coordinate (base64url)
}

// jwksResponse represents the JSON response from a JWKS endpoint.
type jwksResponse struct {
	Keys []JWKSKey `json:"keys"`
}

// jwksCacheTTL is how long we cache JWKS keys before refetching.
const jwksCacheTTL = 1 * time.Hour

// OAuthService manages OAuth 2.0 Authorization Code + PKCE flows.
type OAuthService struct {
	providers    map[string]*OAuthConfig
	pendingFlows sync.Map // state string -> *OAuthState
	jwtService   *JWTService
	userStore    *PersistableUserStore
	sessionStore *SessionStore
	auditLog     *AuthAuditLogger
	jwksCache    map[string]*JWKSKeyCache // keyed by JWKS URL
	mu           sync.RWMutex

	// httpClient is the HTTP client used for token exchange. Replaceable for testing.
	httpClient HTTPClient
}

// HTTPClient is an interface for HTTP requests, allowing test injection.
type HTTPClient interface {
	Do(req *http.Request) (*http.Response, error)
}

// NewOAuthService creates a new OAuthService with the provided dependencies.
func NewOAuthService(jwtService *JWTService, userStore *PersistableUserStore, sessionStore *SessionStore, auditLog *AuthAuditLogger) *OAuthService {
	return &OAuthService{
		providers:    make(map[string]*OAuthConfig),
		jwtService:   jwtService,
		userStore:    userStore,
		sessionStore: sessionStore,
		auditLog:     auditLog,
		jwksCache:    make(map[string]*JWKSKeyCache),
		httpClient:   &http.Client{Timeout: 30 * time.Second},
	}
}

// fetchJWKSKeys fetches and caches JWKS keys from the given URL.
func (s *OAuthService) fetchJWKSKeys(jwksURL string) (map[string]*JWKSKey, error) {
	s.mu.RLock()
	cache, exists := s.jwksCache[jwksURL]
	s.mu.RUnlock()

	if exists {
		cache.mu.RLock()
		if time.Since(cache.fetchedAt) < jwksCacheTTL && len(cache.keys) > 0 {
			keys := cache.keys
			cache.mu.RUnlock()
			return keys, nil
		}
		cache.mu.RUnlock()
	}

	// Fetch fresh keys
	req, err := http.NewRequest(http.MethodGet, jwksURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create JWKS request: %w", err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("JWKS request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("JWKS endpoint returned %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1*1024*1024)) // 1MB limit for JWKS
	if err != nil {
		return nil, fmt.Errorf("failed to read JWKS response: %w", err)
	}

	var jwks jwksResponse
	if err := json.Unmarshal(body, &jwks); err != nil {
		return nil, fmt.Errorf("failed to parse JWKS response: %w", err)
	}

	keys := make(map[string]*JWKSKey, len(jwks.Keys))
	for i := range jwks.Keys {
		k := jwks.Keys[i]
		if k.Use == "sig" || k.Use == "" {
			keys[k.Kid] = &k
		}
	}

	// Update cache
	newCache := &JWKSKeyCache{
		keys:      keys,
		fetchedAt: time.Now(),
	}

	s.mu.Lock()
	s.jwksCache[jwksURL] = newCache
	s.mu.Unlock()

	return keys, nil
}

// verifyJWTSignature verifies the cryptographic signature of a JWT using JWKS.
func (s *OAuthService) verifyJWTSignature(rawToken, jwksURL string) error {
	if jwksURL == "" {
		return fmt.Errorf("JWKS URL not configured for provider")
	}

	parts := strings.SplitN(rawToken, ".", 3)
	if len(parts) != 3 {
		return fmt.Errorf("invalid JWT format: expected 3 parts")
	}

	// Decode header to get kid and alg
	headerBytes, err := decodeJWTSegment(parts[0])
	if err != nil {
		return fmt.Errorf("failed to decode JWT header: %w", err)
	}

	var header struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(headerBytes, &header); err != nil {
		return fmt.Errorf("failed to parse JWT header: %w", err)
	}

	if header.Alg != "RS256" && header.Alg != "ES256" {
		return fmt.Errorf("unsupported JWT algorithm: %s (supported: RS256, ES256)", header.Alg)
	}

	// Fetch JWKS keys
	keys, err := s.fetchJWKSKeys(jwksURL)
	if err != nil {
		return fmt.Errorf("failed to fetch JWKS keys: %w", err)
	}

	jwkKey, exists := keys[header.Kid]
	if !exists {
		return fmt.Errorf("signing key kid=%q not found in JWKS", header.Kid)
	}

	// Compute the signature input: base64url(header).base64url(payload)
	signingInput := parts[0] + "." + parts[1]
	signatureBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return fmt.Errorf("failed to decode JWT signature: %w", err)
	}

	hash := sha256.Sum256([]byte(signingInput))

	switch header.Alg {
	case "RS256":
		pubKey, err := jwksKeyToRSAPublicKey(jwkKey)
		if err != nil {
			return fmt.Errorf("failed to parse RSA public key: %w", err)
		}
		if err := rsa.VerifyPKCS1v15(pubKey, crypto.SHA256, hash[:], signatureBytes); err != nil {
			return fmt.Errorf("RS256 signature verification failed: %w", err)
		}
	case "ES256":
		pubKey, err := jwksKeyToECPublicKey(jwkKey)
		if err != nil {
			return fmt.Errorf("failed to parse EC public key: %w", err)
		}
		if !ecdsa.VerifyASN1(pubKey, hash[:], signatureBytes) {
			return fmt.Errorf("ES256 signature verification failed")
		}
	}

	return nil
}

// jwksKeyToRSAPublicKey converts a JWKSKey to an *rsa.PublicKey.
func jwksKeyToRSAPublicKey(k *JWKSKey) (*rsa.PublicKey, error) {
	if k.Kty != "RSA" {
		return nil, fmt.Errorf("expected RSA key type, got %s", k.Kty)
	}
	nBytes, err := base64.RawURLEncoding.DecodeString(k.N)
	if err != nil {
		return nil, fmt.Errorf("failed to decode RSA modulus: %w", err)
	}
	eBytes, err := base64.RawURLEncoding.DecodeString(k.E)
	if err != nil {
		return nil, fmt.Errorf("failed to decode RSA exponent: %w", err)
	}

	n := new(big.Int).SetBytes(nBytes)
	e := 0
	for _, b := range eBytes {
		e = e<<8 + int(b)
	}

	return &rsa.PublicKey{N: n, E: e}, nil
}

// jwksKeyToECPublicKey converts a JWKSKey to an *ecdsa.PublicKey.
func jwksKeyToECPublicKey(k *JWKSKey) (*ecdsa.PublicKey, error) {
	if k.Kty != "EC" {
		return nil, fmt.Errorf("expected EC key type, got %s", k.Kty)
	}
	xBytes, err := base64.RawURLEncoding.DecodeString(k.X)
	if err != nil {
		return nil, fmt.Errorf("failed to decode EC X coordinate: %w", err)
	}
	yBytes, err := base64.RawURLEncoding.DecodeString(k.Y)
	if err != nil {
		return nil, fmt.Errorf("failed to decode EC Y coordinate: %w", err)
	}

	var curve elliptic.Curve
	switch k.Crv {
	case "P-256":
		curve = elliptic.P256()
	case "P-384":
		curve = elliptic.P384()
	default:
		return nil, fmt.Errorf("unsupported EC curve: %s", k.Crv)
	}

	x := new(big.Int).SetBytes(xBytes)
	y := new(big.Int).SetBytes(yBytes)

	return &ecdsa.PublicKey{Curve: curve, X: x, Y: y}, nil
}

// RegisterProvider adds an OAuth provider configuration.
// Returns an error if the provider ID is empty or already registered.
func (s *OAuthService) RegisterProvider(config OAuthConfig) error {
	if config.ProviderID == "" {
		return fmt.Errorf("provider ID is required")
	}
	if config.ClientID == "" {
		return fmt.Errorf("client ID is required for provider %q", config.ProviderID)
	}
	if config.AuthURL == "" {
		return fmt.Errorf("auth URL is required for provider %q", config.ProviderID)
	}
	if config.TokenURL == "" {
		return fmt.Errorf("token URL is required for provider %q", config.ProviderID)
	}

	// Default scopes
	if len(config.Scopes) == 0 {
		config.Scopes = []string{"openid", "profile", "email"}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.providers[config.ProviderID]; exists {
		return fmt.Errorf("provider %q is already registered", config.ProviderID)
	}

	configCopy := config
	s.providers[config.ProviderID] = &configCopy
	return nil
}

// GetProviders returns public information about all configured providers.
// No secrets (client_secret) are included.
func (s *OAuthService) GetProviders() []OAuthProviderInfo {
	s.mu.RLock()
	defer s.mu.RUnlock()

	result := make([]OAuthProviderInfo, 0, len(s.providers))
	for _, p := range s.providers {
		result = append(result, OAuthProviderInfo{
			ProviderID:  p.ProviderID,
			DisplayName: p.DisplayName,
			AuthURL:     p.AuthURL,
		})
	}
	return result
}

// BeginAuthorize initiates an OAuth 2.0 Authorization Code + PKCE flow.
// It generates state, PKCE code_verifier + code_challenge, and nonce,
// then returns the full authorization URL with all required parameters.
func (s *OAuthService) BeginAuthorize(providerID, redirectURI string) (*OAuthAuthorizeResponse, error) {
	s.mu.RLock()
	provider, exists := s.providers[providerID]
	s.mu.RUnlock()

	if !exists {
		return nil, fmt.Errorf("unknown OAuth provider: %q", providerID)
	}

	// Generate PKCE pair
	codeVerifier, codeChallenge, err := GeneratePKCE()
	if err != nil {
		return nil, fmt.Errorf("failed to generate PKCE: %w", err)
	}

	// Generate state (CSRF token)
	stateBytes := make([]byte, 32)
	if _, err := rand.Read(stateBytes); err != nil {
		return nil, fmt.Errorf("failed to generate state: %w", err)
	}
	state := hex.EncodeToString(stateBytes)

	// Generate nonce for OIDC ID token validation
	nonceBytes := make([]byte, 32)
	if _, err := rand.Read(nonceBytes); err != nil {
		return nil, fmt.Errorf("failed to generate nonce: %w", err)
	}
	nonce := hex.EncodeToString(nonceBytes)

	// Use provider default redirect URI if none specified
	if redirectURI == "" {
		redirectURI = provider.RedirectURI
	}

	now := time.Now()
	oauthState := &OAuthState{
		State:         state,
		CodeVerifier:  codeVerifier,
		CodeChallenge: codeChallenge,
		ProviderID:    providerID,
		RedirectURI:   redirectURI,
		CreatedAt:     now,
		ExpiresAt:     now.Add(oauthStateFlowTTL),
		Nonce:         nonce,
	}

	// Store pending flow
	s.pendingFlows.Store(state, oauthState)

	// Build authorization URL
	authURL, err := buildAuthorizeURL(provider, state, codeChallenge, nonce, redirectURI)
	if err != nil {
		return nil, fmt.Errorf("failed to build authorization URL: %w", err)
	}

	return &OAuthAuthorizeResponse{
		AuthURL:      authURL,
		State:        state,
		CodeVerifier: codeVerifier,
	}, nil
}

// HandleCallback validates the state parameter and exchanges the authorization
// code for tokens using PKCE. On success it creates or updates the user and
// returns a RigRun JWT pair.
func (s *OAuthService) HandleCallback(state, code string) (*OAuthTokenResult, error) {
	if state == "" {
		return nil, fmt.Errorf("state parameter is required")
	}
	if code == "" {
		return nil, fmt.Errorf("authorization code is required")
	}

	// Look up and remove pending flow
	val, ok := s.pendingFlows.LoadAndDelete(state)
	if !ok {
		return nil, fmt.Errorf("unknown or expired OAuth state")
	}

	oauthState, ok := val.(*OAuthState)
	if !ok {
		return nil, fmt.Errorf("corrupted OAuth state")
	}

	// Check expiry
	if time.Now().After(oauthState.ExpiresAt) {
		return nil, fmt.Errorf("OAuth state has expired")
	}

	// Look up provider
	s.mu.RLock()
	provider, exists := s.providers[oauthState.ProviderID]
	s.mu.RUnlock()

	if !exists {
		return nil, fmt.Errorf("OAuth provider %q no longer registered", oauthState.ProviderID)
	}

	// Exchange authorization code for tokens
	tokenBody, err := s.exchangeCode(provider, code, oauthState.CodeVerifier, oauthState.RedirectURI)
	if err != nil {
		if s.auditLog != nil {
			s.auditLog.LogEvent("OAUTH_TOKEN_EXCHANGE_FAILURE", "", "", "", false, map[string]string{
				"provider": oauthState.ProviderID,
				"error":    err.Error(),
			})
		}
		return nil, fmt.Errorf("token exchange failed: %w", err)
	}

	// Parse the token response to extract identity
	var tokenResp tokenExchangeResponse
	if err := json.Unmarshal(tokenBody, &tokenResp); err != nil {
		return nil, fmt.Errorf("failed to parse token response: %w", err)
	}

	// Extract user identity from ID token or userinfo endpoint
	userID, email, role, perms, err := s.extractIdentity(provider, &tokenResp, oauthState)
	if err != nil {
		if s.auditLog != nil {
			s.auditLog.LogEvent("OAUTH_IDENTITY_FAILURE", "", "", "", false, map[string]string{
				"provider": oauthState.ProviderID,
				"error":    err.Error(),
			})
		}
		return nil, fmt.Errorf("failed to extract user identity: %w", err)
	}

	// Generate RigRun JWT pair
	accessToken, err := s.jwtService.GenerateAccessToken(
		userID,
		role,
		perms,
		"",    // session ID
		false, // MFA
		"",    // device ID
	)
	if err != nil {
		return nil, fmt.Errorf("failed to generate access token: %w", err)
	}

	refreshToken, err := GenerateRefreshToken()
	if err != nil {
		return nil, fmt.Errorf("failed to generate refresh token: %w", err)
	}

	if s.auditLog != nil {
		s.auditLog.LogEvent(EventAuthLoginSuccess, userID, "", "", true, map[string]string{
			"provider": oauthState.ProviderID,
			"method":   "oauth",
			"email":    email,
		})
	}

	return &OAuthTokenResult{
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
		ExpiresIn:    int(s.jwtService.GetConfig().AccessTokenTTL.Seconds()),
		UserID:       userID,
		Email:        email,
	}, nil
}

// =============================================================================
// PKCE (RFC 7636)
// =============================================================================

// GeneratePKCE generates a PKCE code verifier and its S256 code challenge.
// The verifier is 32 random bytes encoded as base64url (no padding), producing
// a 43-character string. The challenge is SHA-256(verifier) base64url-encoded.
func GeneratePKCE() (codeVerifier, codeChallenge string, err error) {
	// Generate 32 random bytes for the verifier
	verifierBytes := make([]byte, 32)
	if _, err := rand.Read(verifierBytes); err != nil {
		return "", "", fmt.Errorf("failed to generate PKCE verifier: %w", err)
	}

	// Base64url encode without padding (RFC 7636 Appendix B)
	codeVerifier = base64.RawURLEncoding.EncodeToString(verifierBytes)

	// SHA-256 hash of the ASCII verifier, then base64url encode
	hash := sha256.Sum256([]byte(codeVerifier))
	codeChallenge = base64.RawURLEncoding.EncodeToString(hash[:])

	return codeVerifier, codeChallenge, nil
}

// =============================================================================
// PRIVATE HELPERS
// =============================================================================

// buildAuthorizeURL constructs the full OAuth authorization URL with all
// required query parameters including PKCE and OIDC nonce.
func buildAuthorizeURL(provider *OAuthConfig, state, codeChallenge, nonce, redirectURI string) (string, error) {
	u, err := url.Parse(provider.AuthURL)
	if err != nil {
		return "", fmt.Errorf("invalid auth URL: %w", err)
	}

	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", provider.ClientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("state", state)
	q.Set("code_challenge", codeChallenge)
	q.Set("code_challenge_method", "S256")
	q.Set("nonce", nonce)
	q.Set("scope", strings.Join(provider.Scopes, " "))
	u.RawQuery = q.Encode()

	return u.String(), nil
}

// tokenExchangeResponse is the JSON structure returned by the OAuth token endpoint.
type tokenExchangeResponse struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	RefreshToken string `json:"refresh_token,omitempty"`
	IDToken      string `json:"id_token,omitempty"`
	Scope        string `json:"scope,omitempty"`
}

// userinfoResponse is the JSON structure returned by the OIDC userinfo endpoint.
type userinfoResponse struct {
	Sub   string `json:"sub"`
	Email string `json:"email"`
	Name  string `json:"name"`
}

// extractIdentity extracts user identity from the token exchange response.
// It first tries the ID token; if unavailable, falls back to the userinfo endpoint.
func (s *OAuthService) extractIdentity(provider *OAuthConfig, tokenResp *tokenExchangeResponse, oauthState *OAuthState) (userID, email, role string, perms []string, err error) {
	// Try ID token first
	if tokenResp.IDToken != "" {
		// Verify JWT signature via JWKS before trusting claims.
		// SECURITY: If JWKS URL is empty we MUST NOT skip verification —
		// an unverified ID token could be forged. Return an error instead.
		if provider.JWKSURL == "" {
			log.Printf("OAUTH_JWKS_MISSING | provider=%s reason=jwks_url_empty", provider.ProviderID)
			return "", "", "", nil, fmt.Errorf("ID token present but JWKS URL is not configured for provider %s — cannot verify signature", provider.ProviderID)
		}
		if sigErr := s.verifyJWTSignature(tokenResp.IDToken, provider.JWKSURL); sigErr != nil {
			log.Printf("OAUTH_JWKS_VERIFY_FAIL | provider=%s error=%v", provider.ProviderID, sigErr)
			return "", "", "", nil, fmt.Errorf("ID token signature verification failed: %w", sigErr)
		}

		claims, idErr := parseIDTokenClaims(tokenResp.IDToken, oauthState.Nonce, provider.ClientID)
		if idErr != nil {
			log.Printf("OAUTH_IDTOKEN_PARSE_WARN | provider=%s error=%v", provider.ProviderID, idErr)
			// Fall through to userinfo
		} else {
			role, perms = MapClaimsToRole(claims)
			userID = claims.Subject
			email = claims.Email
			if userID != "" {
				return userID, email, role, perms, nil
			}
		}
	}

	// Fallback: call the userinfo endpoint
	if provider.UserInfoURL != "" && tokenResp.AccessToken != "" {
		info, uiErr := s.fetchUserInfo(provider.UserInfoURL, tokenResp.AccessToken)
		if uiErr != nil {
			log.Printf("OAUTH_USERINFO_WARN | provider=%s error=%v", provider.ProviderID, uiErr)
		} else if info.Sub != "" {
			return info.Sub, info.Email, "user", []string{"read", "write"}, nil
		}
	}

	// Both methods failed
	return "", "", "", nil, fmt.Errorf("could not determine user identity from OAuth provider %q", provider.ProviderID)
}

// parseIDTokenClaims decodes an ID token JWT payload and validates basic claims.
// SECURITY: Cryptographic signature verification via JWKS is performed by the
// caller (extractIdentity) before this function is invoked.
func parseIDTokenClaims(rawToken, nonce, clientID string) (*IDTokenClaims, error) {
	parts := strings.SplitN(rawToken, ".", 3)
	if len(parts) != 3 {
		return nil, fmt.Errorf("invalid JWT format: expected 3 parts, got %d", len(parts))
	}

	payload, err := decodeJWTSegment(parts[1])
	if err != nil {
		return nil, fmt.Errorf("failed to decode ID token payload: %w", err)
	}

	var claims IDTokenClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return nil, fmt.Errorf("failed to parse ID token claims: %w", err)
	}

	// Validate nonce to prevent replay attacks
	if nonce != "" && claims.Nonce != nonce {
		return nil, fmt.Errorf("nonce mismatch: expected %q, got %q", nonce, claims.Nonce)
	}

	// Validate audience
	if clientID != "" && claims.Audience != clientID {
		return nil, fmt.Errorf("audience mismatch: expected %q, got %q", clientID, claims.Audience)
	}

	// Validate expiry
	now := time.Now().Unix()
	if claims.Expiry != 0 && now > claims.Expiry {
		return nil, fmt.Errorf("ID token has expired")
	}

	if claims.Subject == "" {
		return nil, fmt.Errorf("ID token missing sub claim")
	}

	return &claims, nil
}

// fetchUserInfo calls the OIDC userinfo endpoint with the access token.
func (s *OAuthService) fetchUserInfo(userInfoURL, accessToken string) (*userinfoResponse, error) {
	req, err := http.NewRequest(http.MethodGet, userInfoURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create userinfo request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("userinfo request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("userinfo endpoint returned %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1*1024*1024)) // 1MB limit for userinfo
	if err != nil {
		return nil, fmt.Errorf("failed to read userinfo response: %w", err)
	}

	var info userinfoResponse
	if err := json.Unmarshal(body, &info); err != nil {
		return nil, fmt.Errorf("failed to parse userinfo response: %w", err)
	}

	return &info, nil
}

// exchangeCode performs the HTTP POST to the token endpoint to exchange an
// authorization code for tokens using the PKCE code verifier.
func (s *OAuthService) exchangeCode(provider *OAuthConfig, code, codeVerifier, redirectURI string) ([]byte, error) {
	data := url.Values{}
	data.Set("grant_type", "authorization_code")
	data.Set("code", code)
	data.Set("redirect_uri", redirectURI)
	data.Set("client_id", provider.ClientID)
	data.Set("code_verifier", codeVerifier)

	if provider.ClientSecret != "" {
		data.Set("client_secret", provider.ClientSecret)
	}

	req, err := http.NewRequest(http.MethodPost, provider.TokenURL, strings.NewReader(data.Encode()))
	if err != nil {
		return nil, fmt.Errorf("failed to create token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("token endpoint request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1*1024*1024)) // 1MB limit for token response
	if err != nil {
		return nil, fmt.Errorf("failed to read token response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("token endpoint returned %d: %s", resp.StatusCode, string(body))
	}

	return body, nil
}
