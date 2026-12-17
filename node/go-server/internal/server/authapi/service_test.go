// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package authapi

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jeranaias/mycelium/internal/auth"
	"github.com/jeranaias/mycelium/internal/httputil"
)

// -----------------------------------------------------------------------
// TEST HELPERS
// -----------------------------------------------------------------------

// testJWTService creates a JWTService with an in-memory RSA key.
func testJWTService(t *testing.T) *auth.JWTService {
	t.Helper()
	svc, err := auth.NewJWTService(auth.JWTConfig{
		Issuer:          "test-rigrun",
		AccessTokenTTL:  15 * time.Minute,
		RefreshTokenTTL: 7 * 24 * time.Hour,
	})
	if err != nil {
		t.Fatalf("failed to create JWT service: %v", err)
	}
	return svc
}

// testUserStoreWithName creates a UserStore with one test user using the given username.
// Each test must use a unique username to avoid cross-contamination via the global lockout manager.
func testUserStoreWithName(t *testing.T, username string) *auth.UserStore {
	t.Helper()
	store := auth.NewUserStore()
	if _, err := store.CreateUser(username, "Password123!", "user"); err != nil {
		t.Fatalf("failed to create test user: %v", err)
	}
	return store
}

// testAPIKeyStore creates an APIKeyStore backed by a temp file.
func testAPIKeyStore(t *testing.T) *auth.APIKeyStore {
	t.Helper()
	dir := t.TempDir()
	storePath := filepath.Join(dir, "apikeys.json")
	hmacKey := []byte("test-hmac-key-32-bytes-long!!!!!")
	logger := auth.NewAuthAuditLogger(log.New(os.Stderr, "", 0))
	return auth.NewAPIKeyStore(storePath, hmacKey, logger)
}

// newAuthTestMux creates a Service with the given dependencies and registers routes.
func newAuthTestMux(t *testing.T, opts ...func(s *serviceOpts)) (*http.ServeMux, *Service) {
	t.Helper()
	o := &serviceOpts{}
	for _, fn := range opts {
		fn(o)
	}
	svc := NewService(
		o.jwtService,
		o.userStore,
		o.revocationSet,
		o.refreshStore,
		o.apiKeyStore,
		o.sessionStore,
		o.oauthService,
		o.mfaService,
		o.persistableUserStore,
		o.resetTokenStore,
		o.notifier,
	)
	mux := http.NewServeMux()
	svc.RegisterRoutes(mux)
	return mux, svc
}

type serviceOpts struct {
	jwtService          *auth.JWTService
	userStore           *auth.UserStore
	revocationSet       *auth.RevocationSet
	refreshStore        *auth.RefreshTokenStore
	apiKeyStore         *auth.APIKeyStore
	sessionStore        *auth.SessionStore
	oauthService        *auth.OAuthService
	mfaService          *auth.MFAService
	persistableUserStore *auth.PersistableUserStore
	resetTokenStore     *auth.ResetTokenStore
	notifier            auth.Notifier
}

func withJWT(j *auth.JWTService) func(s *serviceOpts) {
	return func(s *serviceOpts) { s.jwtService = j }
}
func withUserStore(u *auth.UserStore) func(s *serviceOpts) {
	return func(s *serviceOpts) { s.userStore = u }
}
func withRefreshStore(r *auth.RefreshTokenStore) func(s *serviceOpts) {
	return func(s *serviceOpts) { s.refreshStore = r }
}
func withRevocationSet(r *auth.RevocationSet) func(s *serviceOpts) {
	return func(s *serviceOpts) { s.revocationSet = r }
}
func withAPIKeyStore(a *auth.APIKeyStore) func(s *serviceOpts) {
	return func(s *serviceOpts) { s.apiKeyStore = a }
}

// reqWithClaims attaches JWT claims to the request context (simulating JWT middleware).
func reqWithClaims(r *http.Request, userID, role string) *http.Request {
	claims := &auth.RigRunClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   userID,
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(15 * time.Minute)),
			ID:        "test-jti-123",
		},
		Role: role,
	}
	ctx := httputil.WithClaims(r.Context(), claims)
	return r.WithContext(ctx)
}

// reqWithScopedClaims attaches JWT claims with scopes and MFA to the request context.
// Used for testing endpoints that require RequireScopeOrAdmin and/or RequireMFA middleware.
func reqWithScopedClaims(r *http.Request, userID, role string, scopes []string, mfa bool) *http.Request {
	claims := &auth.RigRunClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   userID,
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(15 * time.Minute)),
			ID:        "test-jti-123",
		},
		Role:  role,
		Perms: scopes,
		MFA:   mfa,
	}
	ctx := httputil.WithClaims(r.Context(), claims)
	return r.WithContext(ctx)
}

// -----------------------------------------------------------------------
// LOGIN TESTS
// -----------------------------------------------------------------------

func TestLogin_Success(t *testing.T) {
	t.Parallel()
	const user = "login-success-user"
	jwtSvc := testJWTService(t)
	userStore := testUserStoreWithName(t, user)
	refreshStore := auth.NewRefreshTokenStore()

	mux, _ := newAuthTestMux(t,
		withJWT(jwtSvc),
		withUserStore(userStore),
		withRefreshStore(refreshStore),
	)

	body, _ := json.Marshal(LoginRequest{
		Username: user,
		Password: "Password123!",
	})
	req := httptest.NewRequest("POST", "/api/v1/auth/login", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp LoginSuccessResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if resp.AccessToken == "" {
		t.Error("expected non-empty access token")
	}
	if resp.RefreshToken == "" {
		t.Error("expected non-empty refresh token")
	}
	if resp.TokenType != "Bearer" {
		t.Errorf("expected token_type=Bearer, got %q", resp.TokenType)
	}
	if resp.User.Username != user {
		t.Errorf("expected username=%s, got %q", user, resp.User.Username)
	}
}

func TestLogin_InvalidCredentials(t *testing.T) {
	t.Parallel()
	const user = "login-invalid-user"
	jwtSvc := testJWTService(t)
	userStore := testUserStoreWithName(t, user)

	mux, _ := newAuthTestMux(t,
		withJWT(jwtSvc),
		withUserStore(userStore),
	)

	body, _ := json.Marshal(LoginRequest{
		Username: user,
		Password: "WrongPassword",
	})
	req := httptest.NewRequest("POST", "/api/v1/auth/login", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestLogin_MissingFields(t *testing.T) {
	t.Parallel()
	mux, _ := newAuthTestMux(t, withUserStore(testUserStoreWithName(t, "login-missing-user")))

	body := `{"username":"login-missing-user"}`
	req := httptest.NewRequest("POST", "/api/v1/auth/login", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for missing password, got %d", rec.Code)
	}
}

func TestLogin_NilUserStore(t *testing.T) {
	t.Parallel()
	mux, _ := newAuthTestMux(t) // no stores

	body, _ := json.Marshal(LoginRequest{
		Username: "testuser",
		Password: "Password123!",
	})
	req := httptest.NewRequest("POST", "/api/v1/auth/login", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 (user store not configured), got %d: %s", rec.Code, rec.Body.String())
	}
}

// -----------------------------------------------------------------------
// TOKEN REFRESH
// -----------------------------------------------------------------------

func TestRefresh_Success(t *testing.T) {
	t.Parallel()
	const user = "refresh-success-user"
	jwtSvc := testJWTService(t)
	userStore := testUserStoreWithName(t, user)
	refreshStore := auth.NewRefreshTokenStore()

	mux, _ := newAuthTestMux(t,
		withJWT(jwtSvc),
		withUserStore(userStore),
		withRefreshStore(refreshStore),
	)

	// First, login to get a refresh token.
	loginBody, _ := json.Marshal(LoginRequest{
		Username: user,
		Password: "Password123!",
	})
	loginReq := httptest.NewRequest("POST", "/api/v1/auth/login", bytes.NewReader(loginBody))
	loginReq.Header.Set("Content-Type", "application/json")
	loginRec := httptest.NewRecorder()
	mux.ServeHTTP(loginRec, loginReq)

	if loginRec.Code != http.StatusOK {
		t.Fatalf("login failed: %d: %s", loginRec.Code, loginRec.Body.String())
	}

	var loginResp LoginSuccessResponse
	if err := json.Unmarshal(loginRec.Body.Bytes(), &loginResp); err != nil {
		t.Fatalf("invalid login JSON: %v", err)
	}

	// Now use the refresh token.
	refreshBody, _ := json.Marshal(RefreshTokenRequest{
		RefreshToken: loginResp.RefreshToken,
	})
	refreshReq := httptest.NewRequest("POST", "/api/v1/auth/refresh", bytes.NewReader(refreshBody))
	refreshReq.Header.Set("Content-Type", "application/json")
	refreshRec := httptest.NewRecorder()
	mux.ServeHTTP(refreshRec, refreshReq)

	if refreshRec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", refreshRec.Code, refreshRec.Body.String())
	}

	var refreshResp LoginSuccessResponse
	if err := json.Unmarshal(refreshRec.Body.Bytes(), &refreshResp); err != nil {
		t.Fatalf("invalid refresh JSON: %v", err)
	}
	if refreshResp.AccessToken == "" {
		t.Error("expected new access token")
	}
	if refreshResp.RefreshToken == "" {
		t.Error("expected new refresh token")
	}
	// New refresh token must be different (rotation).
	if refreshResp.RefreshToken == loginResp.RefreshToken {
		t.Error("refresh token was not rotated")
	}
}

func TestRefresh_MissingToken(t *testing.T) {
	t.Parallel()
	mux, _ := newAuthTestMux(t,
		withJWT(testJWTService(t)),
		withUserStore(testUserStoreWithName(t, "refresh-missing-user")),
		withRefreshStore(auth.NewRefreshTokenStore()),
	)

	body := `{"refresh_token":""}`
	req := httptest.NewRequest("POST", "/api/v1/auth/refresh", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", rec.Code)
	}
}

func TestRefresh_NilDependencies(t *testing.T) {
	t.Parallel()
	mux, _ := newAuthTestMux(t) // no stores

	body := `{"refresh_token":"some-token"}`
	req := httptest.NewRequest("POST", "/api/v1/auth/refresh", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 (not configured), got %d", rec.Code)
	}
}

// -----------------------------------------------------------------------
// LOGOUT
// -----------------------------------------------------------------------

func TestLogout_NoContent(t *testing.T) {
	t.Parallel()
	revSet := auth.NewRevocationSet()
	defer revSet.Close()

	mux, _ := newAuthTestMux(t, withRevocationSet(revSet))

	req := httptest.NewRequest("POST", "/api/v1/auth/logout", bytes.NewBufferString("{}"))
	req.Header.Set("Content-Type", "application/json")
	// Attach claims so revocation logic fires.
	req = reqWithClaims(req, "user-1", "user")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d: %s", rec.Code, rec.Body.String())
	}
}

// -----------------------------------------------------------------------
// JWKS ENDPOINT
// -----------------------------------------------------------------------

func TestJWKS_WithService(t *testing.T) {
	t.Parallel()
	jwtSvc := testJWTService(t)
	mux, _ := newAuthTestMux(t, withJWT(jwtSvc))

	req := httptest.NewRequest("GET", "/.well-known/jwks.json", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	// Should have Cache-Control header.
	if cc := rec.Header().Get("Cache-Control"); cc == "" {
		t.Error("expected Cache-Control header")
	}

	// Should be valid JSON with a "keys" array.
	var resp map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if _, ok := resp["keys"]; !ok {
		t.Error("expected 'keys' field in JWKS response")
	}
}

func TestJWKS_NilService(t *testing.T) {
	t.Parallel()
	mux, _ := newAuthTestMux(t) // no JWT service

	req := httptest.NewRequest("GET", "/.well-known/jwks.json", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	var resp map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	keys, ok := resp["keys"].([]interface{})
	if !ok {
		t.Fatal("expected 'keys' to be an array")
	}
	if len(keys) != 0 {
		t.Errorf("expected empty keys array, got %d keys", len(keys))
	}
}

// -----------------------------------------------------------------------
// API KEY CRUD (v1 prefix)
// -----------------------------------------------------------------------

func TestApiKey_CreateAndList(t *testing.T) {
	t.Parallel()
	apiKeyStore := testAPIKeyStore(t)
	mux, _ := newAuthTestMux(t, withAPIKeyStore(apiKeyStore))

	// Create an API key via /v1/auth/apikeys.
	createBody, _ := json.Marshal(CreateApiKeyRequest{
		Name:      "Test Key",
		ExpiresIn: 3600,
	})
	createReq := httptest.NewRequest("POST", "/v1/auth/apikeys", bytes.NewReader(createBody))
	createReq.Header.Set("Content-Type", "application/json")
	createReq = reqWithScopedClaims(createReq, "test-user", "user", []string{"apikeys"}, true)
	createRec := httptest.NewRecorder()
	mux.ServeHTTP(createRec, createReq)

	if createRec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", createRec.Code, createRec.Body.String())
	}

	var createResp CreateApiKeyResponse
	if err := json.Unmarshal(createRec.Body.Bytes(), &createResp); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if createResp.Key == "" {
		t.Error("expected raw key in create response")
	}
	if createResp.Name != "Test Key" {
		t.Errorf("expected name='Test Key', got %q", createResp.Name)
	}

	// List keys via /v1/auth/apikeys (same user as create).
	listReq := httptest.NewRequest("GET", "/v1/auth/apikeys", nil)
	listReq = reqWithClaims(listReq, "test-user", "user")
	listRec := httptest.NewRecorder()
	mux.ServeHTTP(listRec, listReq)

	if listRec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", listRec.Code)
	}

	var keys []ApiKeyInfo
	if err := json.Unmarshal(listRec.Body.Bytes(), &keys); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if len(keys) != 1 {
		t.Fatalf("expected 1 key, got %d", len(keys))
	}
	if keys[0].Name != "Test Key" {
		t.Errorf("expected key name='Test Key', got %q", keys[0].Name)
	}
}

func TestApiKey_CreateMissingName(t *testing.T) {
	t.Parallel()
	mux, _ := newAuthTestMux(t, withAPIKeyStore(testAPIKeyStore(t)))

	body := `{"name":""}`
	req := httptest.NewRequest("POST", "/v1/auth/apikeys", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req = reqWithScopedClaims(req, "test-user", "user", []string{"apikeys"}, true)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for missing name, got %d", rec.Code)
	}
}

func TestApiKey_RevokeByID(t *testing.T) {
	t.Parallel()
	apiKeyStore := testAPIKeyStore(t)
	mux, _ := newAuthTestMux(t, withAPIKeyStore(apiKeyStore))

	// Create a key first (as "test-user" to match the revoke request claims).
	result, err := apiKeyStore.CreateKey("test-user", "Revoke Me", nil, time.Time{})
	if err != nil {
		t.Fatalf("failed to create key: %v", err)
	}

	// Revoke via DELETE /v1/auth/apikeys/{id}.
	req := httptest.NewRequest("DELETE", "/v1/auth/apikeys/"+result.KeyInfo.ID, nil)
	req = reqWithScopedClaims(req, "test-user", "user", []string{"apikeys"}, true)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d: %s", rec.Code, rec.Body.String())
	}
}

// -----------------------------------------------------------------------
// API KEY CRUD (/api/v1 prefix — requires claims in context)
// -----------------------------------------------------------------------

func TestAPIKey_CreateV2WithClaims(t *testing.T) {
	t.Parallel()
	apiKeyStore := testAPIKeyStore(t)
	mux, _ := newAuthTestMux(t, withAPIKeyStore(apiKeyStore))

	body, _ := json.Marshal(CreateAPIKeyRequest{
		Name:   "V2 Key",
		Scopes: []string{"chat:read"},
	})
	req := httptest.NewRequest("POST", "/api/v1/auth/apikeys", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req = reqWithScopedClaims(req, "user-42", "user", []string{"apikeys"}, true)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp CreateAPIKeyResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if resp.Key == "" {
		t.Error("expected raw key in response")
	}
}

func TestAPIKey_ListV2NoClaims(t *testing.T) {
	t.Parallel()
	mux, _ := newAuthTestMux(t, withAPIKeyStore(testAPIKeyStore(t)))

	// No claims attached — should get 401.
	req := httptest.NewRequest("GET", "/api/v1/auth/apikeys", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 (no claims), got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestAPIKey_RevokeV2WithClaims(t *testing.T) {
	t.Parallel()
	apiKeyStore := testAPIKeyStore(t)
	mux, _ := newAuthTestMux(t, withAPIKeyStore(apiKeyStore))

	// Create a key for user-42.
	result, err := apiKeyStore.CreateKey("user-42", "To Revoke", nil, time.Time{})
	if err != nil {
		t.Fatalf("failed to create key: %v", err)
	}

	req := httptest.NewRequest("DELETE", "/api/v1/auth/apikeys/"+result.KeyInfo.ID, nil)
	req = reqWithScopedClaims(req, "user-42", "user", []string{"apikeys"}, true)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestAPIKey_NilStoreReturns500(t *testing.T) {
	t.Parallel()
	mux, _ := newAuthTestMux(t) // no API key store

	body, _ := json.Marshal(CreateAPIKeyRequest{Name: "Test", Scopes: []string{}})
	req := httptest.NewRequest("POST", "/api/v1/auth/apikeys", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req = reqWithScopedClaims(req, "user-1", "user", []string{"apikeys"}, true)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 (store not configured), got %d", rec.Code)
	}
}

// -----------------------------------------------------------------------
// HELPER: ensure test cleanup of RevocationSet goroutine
// -----------------------------------------------------------------------

// TestLogout_WithRefreshToken tests logout via refresh token in body.
func TestLogout_WithRefreshToken(t *testing.T) {
	t.Parallel()
	refreshStore := auth.NewRefreshTokenStore()
	revSet := auth.NewRevocationSet()
	defer revSet.Close()

	mux, _ := newAuthTestMux(t,
		withRevocationSet(revSet),
		withRefreshStore(refreshStore),
	)

	// Store a fake refresh token.
	fakeToken := "rrt_abc123"
	hash := auth.Sha256Hex(fakeToken)
	refreshStore.Store("user-1", hash, 7*24*time.Hour)

	body, _ := json.Marshal(map[string]string{
		"refresh_token": fakeToken,
	})
	req := httptest.NewRequest("POST", "/api/v1/auth/logout", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d", rec.Code)
	}

	// Verify the refresh token is now invalid.
	_, err := refreshStore.Validate(hash)
	if err == nil {
		t.Error("expected refresh token to be revoked after logout")
	}
}

// -----------------------------------------------------------------------
// API KEY ROUND-TRIP PERSISTENCE
// -----------------------------------------------------------------------

func TestAPIKey_CreateAndGet_Persistence(t *testing.T) {
	t.Parallel()
	apiKeyStore := testAPIKeyStore(t)
	mux, _ := newAuthTestMux(t, withAPIKeyStore(apiKeyStore))

	// Step 1: Create an API key via POST /v1/auth/apikeys.
	createBody, _ := json.Marshal(CreateApiKeyRequest{
		Name:      "Persistence Key",
		ExpiresIn: 7200,
	})
	createReq := httptest.NewRequest("POST", "/v1/auth/apikeys", bytes.NewReader(createBody))
	createReq.Header.Set("Content-Type", "application/json")
	createReq = reqWithScopedClaims(createReq, "test-user", "user", []string{"apikeys"}, true)
	createRec := httptest.NewRecorder()
	mux.ServeHTTP(createRec, createReq)

	if createRec.Code != http.StatusCreated {
		t.Fatalf("create: expected 201, got %d: %s", createRec.Code, createRec.Body.String())
	}

	var createResp CreateApiKeyResponse
	if err := json.Unmarshal(createRec.Body.Bytes(), &createResp); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	if createResp.Key == "" {
		t.Fatal("expected non-empty raw key from create")
	}
	if createResp.Name != "Persistence Key" {
		t.Errorf("create name = %q, want %q", createResp.Name, "Persistence Key")
	}

	// Step 2: List keys via GET /v1/auth/apikeys (same user as create).
	listReq := httptest.NewRequest("GET", "/v1/auth/apikeys", nil)
	listReq = reqWithClaims(listReq, "test-user", "user")
	listRec := httptest.NewRecorder()
	mux.ServeHTTP(listRec, listReq)

	if listRec.Code != http.StatusOK {
		t.Fatalf("list: expected 200, got %d: %s", listRec.Code, listRec.Body.String())
	}

	var keys []ApiKeyInfo
	if err := json.Unmarshal(listRec.Body.Bytes(), &keys); err != nil {
		t.Fatalf("decode list response: %v", err)
	}

	// Step 3: Assert the created key appears in the list with matching name.
	found := false
	for _, k := range keys {
		if k.Name == "Persistence Key" {
			found = true
			if k.ID == "" {
				t.Error("expected non-empty ID in listed key")
			}
			if k.CreatedAt.IsZero() {
				t.Error("expected non-zero created_at in listed key")
			}
			break
		}
	}
	if !found {
		t.Errorf("created key %q not found in list of %d keys", "Persistence Key", len(keys))
	}
}

// -----------------------------------------------------------------------
// OPTION HELPERS — password reset tests
// -----------------------------------------------------------------------

func withResetTokenStore(r *auth.ResetTokenStore) func(s *serviceOpts) {
	return func(s *serviceOpts) { s.resetTokenStore = r }
}
func withPersistableUserStore(p *auth.PersistableUserStore) func(s *serviceOpts) {
	return func(s *serviceOpts) { s.persistableUserStore = p }
}
func withNotifier(n auth.Notifier) func(s *serviceOpts) {
	return func(s *serviceOpts) { s.notifier = n }
}
func withSessionStore(ss *auth.SessionStore) func(s *serviceOpts) {
	return func(s *serviceOpts) { s.sessionStore = ss }
}

// testPersistableUserStore creates a PersistableUserStore with no on-disk persistence,
// and adds a single user with the given email and password.
func testPersistableUserStore(t *testing.T, email, password string) *auth.PersistableUserStore {
	t.Helper()
	store, err := auth.NewPersistableUserStore("") // in-memory only
	if err != nil {
		t.Fatalf("failed to create PersistableUserStore: %v", err)
	}
	if _, err := store.CreateUser(email, password, "user"); err != nil {
		t.Fatalf("failed to create test user: %v", err)
	}
	return store
}

// -----------------------------------------------------------------------
// PASSWORD RESET REQUEST (HandlePasswordResetRequest)
// -----------------------------------------------------------------------

func TestPasswordResetRequest_ValidEmail(t *testing.T) {
	t.Parallel()
	const testEmail = "reset-req-valid@example.com"
	const testPassword = "OldPassword123!"

	userStore := testPersistableUserStore(t, testEmail, testPassword)
	resetStore := auth.NewResetTokenStore()
	defer resetStore.Stop()

	mux, _ := newAuthTestMux(t,
		withPersistableUserStore(userStore),
		withResetTokenStore(resetStore),
		withNotifier(&auth.LogNotifier{}),
	)

	body, _ := json.Marshal(PasswordResetRequestPayload{
		Email: testEmail,
	})
	req := httptest.NewRequest("POST", "/api/v1/auth/password/reset-request", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp PasswordResetRequestResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if resp.Message == "" {
		t.Error("expected non-empty message in response")
	}
}

func TestPasswordResetRequest_NonExistentEmail(t *testing.T) {
	t.Parallel()
	// Even for unknown emails, the endpoint should return 200 (anti-enumeration).
	userStore := testPersistableUserStore(t, "existing@example.com", "OldPassword123!")
	resetStore := auth.NewResetTokenStore()
	defer resetStore.Stop()

	mux, _ := newAuthTestMux(t,
		withPersistableUserStore(userStore),
		withResetTokenStore(resetStore),
		withNotifier(&auth.LogNotifier{}),
	)

	body, _ := json.Marshal(PasswordResetRequestPayload{
		Email: "nonexistent@example.com",
	})
	req := httptest.NewRequest("POST", "/api/v1/auth/password/reset-request", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	// Must still return 200 to prevent email enumeration.
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 (anti-enumeration), got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestPasswordResetRequest_MissingEmail(t *testing.T) {
	t.Parallel()
	mux, _ := newAuthTestMux(t,
		withResetTokenStore(auth.NewResetTokenStore()),
	)

	body := `{"email":""}`
	req := httptest.NewRequest("POST", "/api/v1/auth/password/reset-request", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty email, got %d: %s", rec.Code, rec.Body.String())
	}

	// Verify the error response is a ProblemDetails with the correct type.
	var prob map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if prob["title"] != "Missing Required Fields" {
		t.Errorf("expected title='Missing Required Fields', got %q", prob["title"])
	}
}

func TestPasswordResetRequest_InvalidJSON(t *testing.T) {
	t.Parallel()
	mux, _ := newAuthTestMux(t,
		withResetTokenStore(auth.NewResetTokenStore()),
	)

	req := httptest.NewRequest("POST", "/api/v1/auth/password/reset-request", bytes.NewBufferString("{not json"))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid JSON, got %d: %s", rec.Code, rec.Body.String())
	}
}

// -----------------------------------------------------------------------
// PASSWORD RESET (HandlePasswordReset)
// -----------------------------------------------------------------------

func TestPasswordReset_ValidToken(t *testing.T) {
	t.Parallel()
	const testEmail = "reset-valid@example.com"
	const oldPassword = "OldPassword123!"
	const newPassword = "NewStrongPwd456!"

	userStore := testPersistableUserStore(t, testEmail, oldPassword)
	resetStore := auth.NewResetTokenStore()
	defer resetStore.Stop()

	// Look up the user to get its ID.
	user, err := userStore.GetByEmail(testEmail)
	if err != nil {
		t.Fatalf("failed to get user: %v", err)
	}

	// Create a real token through the store.
	token, err := resetStore.CreateToken(user.ID, testEmail)
	if err != nil {
		t.Fatalf("failed to create reset token: %v", err)
	}

	mux, _ := newAuthTestMux(t,
		withPersistableUserStore(userStore),
		withResetTokenStore(resetStore),
	)

	body, _ := json.Marshal(PasswordResetPayload{
		Token:       token,
		NewPassword: newPassword,
	})
	req := httptest.NewRequest("POST", "/api/v1/auth/password/reset", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp PasswordChangeResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if resp.Message == "" {
		t.Error("expected non-empty success message")
	}
}

func TestPasswordReset_InvalidToken(t *testing.T) {
	t.Parallel()
	resetStore := auth.NewResetTokenStore()
	defer resetStore.Stop()

	mux, _ := newAuthTestMux(t,
		withPersistableUserStore(testPersistableUserStore(t, "reset-inv@example.com", "OldPassword123!")),
		withResetTokenStore(resetStore),
	)

	body, _ := json.Marshal(PasswordResetPayload{
		Token:       "completely-bogus-token",
		NewPassword: "NewStrongPwd456!",
	})
	req := httptest.NewRequest("POST", "/api/v1/auth/password/reset", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid token, got %d: %s", rec.Code, rec.Body.String())
	}

	var prob map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if prob["title"] != "Invalid or Expired Token" {
		t.Errorf("expected title='Invalid or Expired Token', got %q", prob["title"])
	}
}

func TestPasswordReset_TokenSingleUse(t *testing.T) {
	t.Parallel()
	const testEmail = "reset-reuse@example.com"
	const oldPassword = "OldPassword123!"
	const newPassword = "NewStrongPwd456!"

	userStore := testPersistableUserStore(t, testEmail, oldPassword)
	resetStore := auth.NewResetTokenStore()
	defer resetStore.Stop()

	user, _ := userStore.GetByEmail(testEmail)
	token, _ := resetStore.CreateToken(user.ID, testEmail)

	mux, _ := newAuthTestMux(t,
		withPersistableUserStore(userStore),
		withResetTokenStore(resetStore),
	)

	// First use: should succeed.
	body, _ := json.Marshal(PasswordResetPayload{
		Token:       token,
		NewPassword: newPassword,
	})
	req := httptest.NewRequest("POST", "/api/v1/auth/password/reset", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("first reset: expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	// Second use with same token: should fail.
	body2, _ := json.Marshal(PasswordResetPayload{
		Token:       token,
		NewPassword: "AnotherPwd789!@#",
	})
	req2 := httptest.NewRequest("POST", "/api/v1/auth/password/reset", bytes.NewReader(body2))
	req2.Header.Set("Content-Type", "application/json")
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, req2)

	if rec2.Code != http.StatusBadRequest {
		t.Fatalf("second reset: expected 400 (token consumed), got %d: %s", rec2.Code, rec2.Body.String())
	}
}

func TestPasswordReset_MissingFields(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		body string
	}{
		{"missing_token", `{"new_password":"NewStrongPwd456!"}`},
		{"missing_password", `{"token":"some-token"}`},
		{"both_empty", `{"token":"","new_password":""}`},
	}

	resetStore := auth.NewResetTokenStore()
	defer resetStore.Stop()

	mux, _ := newAuthTestMux(t,
		withResetTokenStore(resetStore),
	)

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("POST", "/api/v1/auth/password/reset", bytes.NewBufferString(tc.body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("expected 400 for %s, got %d: %s", tc.name, rec.Code, rec.Body.String())
			}
		})
	}
}

func TestPasswordReset_WeakPassword(t *testing.T) {
	t.Parallel()
	const testEmail = "reset-weak@example.com"
	const oldPassword = "OldPassword123!"

	userStore := testPersistableUserStore(t, testEmail, oldPassword)
	resetStore := auth.NewResetTokenStore()
	defer resetStore.Stop()

	user, _ := userStore.GetByEmail(testEmail)
	token, _ := resetStore.CreateToken(user.ID, testEmail)

	mux, _ := newAuthTestMux(t,
		withPersistableUserStore(userStore),
		withResetTokenStore(resetStore),
	)

	// "short" doesn't meet 12-char minimum or complexity requirements.
	body, _ := json.Marshal(PasswordResetPayload{
		Token:       token,
		NewPassword: "short",
	})
	req := httptest.NewRequest("POST", "/api/v1/auth/password/reset", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for weak password, got %d: %s", rec.Code, rec.Body.String())
	}

	var prob map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if prob["title"] != "Password Policy Violation" {
		t.Errorf("expected title='Password Policy Violation', got %q", prob["title"])
	}
}

func TestPasswordReset_NilResetTokenStore(t *testing.T) {
	t.Parallel()
	mux, _ := newAuthTestMux(t) // no stores

	body, _ := json.Marshal(PasswordResetPayload{
		Token:       "some-token",
		NewPassword: "NewStrongPwd456!",
	})
	req := httptest.NewRequest("POST", "/api/v1/auth/password/reset", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 (store not configured), got %d: %s", rec.Code, rec.Body.String())
	}
}

// Ensure the context import is used by at least one helper.
var _ = context.Background
