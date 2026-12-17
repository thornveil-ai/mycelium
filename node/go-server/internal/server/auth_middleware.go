// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log"
	"net/http"
	"strings"

	"github.com/jeranaias/mycelium/internal/auth"
	"github.com/jeranaias/mycelium/internal/httputil"
)

// contextKey is a private type for context keys to avoid collisions with
// keys from other packages.
type contextKey int

const (
	// traceIDContextKey is the context key for the per-request trace ID.
	traceIDContextKey contextKey = iota
)

// publicPaths is the set of exact paths that do not require authentication.
var publicPaths = map[string]bool{
	"/health":                             true,
	"/metrics":                            true, // Prometheus scrape endpoint
	"/v1/version":                         true,
	"/.well-known/jwks.json":              true,
	"/api/v1/auth/login":                  true,
	"/api/v1/auth/refresh":                true,
	"/api/v1/auth/password/reset-request": true,
	// Also allow the existing route patterns
	"/v1/auth/login":                   true,
	"/v1/auth/refresh":                 true,
	"/v1/auth/.well-known/jwks.json":   true,
}

// publicPathPrefixes is the set of path prefixes that do not require authentication.
// Used for dynamic routes like /share/{shareId}.
var publicPathPrefixes = []string{
	"/share/",
}

// JWTAuthMiddleware returns HTTP middleware that validates JWT access tokens
// and API keys.
//
// Token handling:
//   - If no Authorization header is present and the path is public, the request passes through.
//   - If the token starts with "rr_live_", it is validated against the API key store.
//   - Otherwise, the token is parsed as a JWT, verified with RS256, and checked against the revocation set.
//   - Valid claims are added to the request context.
func JWTAuthMiddleware(jwtService *auth.JWTService, revocationSet *auth.RevocationSet, apiKeyStore ...*auth.APIKeyStore) func(http.Handler) http.Handler {
	var keyStore *auth.APIKeyStore
	if len(apiKeyStore) > 0 {
		keyStore = apiKeyStore[0]
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Always pass through CORS preflight requests so the
			// CORSMiddleware can add Access-Control-Allow-* headers.
			if r.Method == http.MethodOptions {
				next.ServeHTTP(w, r)
				return
			}

			// Check if path is public
			if isPublicPath(r.URL.Path) {
				next.ServeHTTP(w, r)
				return
			}

			// Extract Authorization header
			authHeader := r.Header.Get("Authorization")
			if authHeader == "" {
				writeProblemResponse(w, http.StatusUnauthorized, "urn:rigrun:error:authentication:missing", "Authentication Required", "No authentication credentials provided. Include a Bearer token in the Authorization header.")
				return
			}

			// Must be Bearer scheme
			if !strings.HasPrefix(authHeader, "Bearer ") {
				writeProblemResponse(w, http.StatusUnauthorized, "urn:rigrun:error:authentication:invalid", "Invalid Authentication", "Authorization header must use Bearer scheme.")
				return
			}

			tokenString := strings.TrimPrefix(authHeader, "Bearer ")

			// Check if this is an API key (rr_live_ prefix)
			if strings.HasPrefix(tokenString, "rr_live_") {
				if keyStore == nil {
					writeProblemResponse(w, http.StatusUnauthorized, "urn:rigrun:error:authentication:api_key_unsupported", "API Key Not Supported", "API key store not configured.")
					return
				}

				apiKey, err := keyStore.ValidateKey(tokenString)
				if err != nil {
					log.Printf("AUTH_APIKEY_INVALID | error=%v path=%s", err, r.URL.Path)
					writeProblemResponse(w, http.StatusUnauthorized, "urn:rigrun:error:authentication:invalid", "Invalid API Key", "API key is invalid, expired, or revoked.")
					return
				}

				// Build synthetic JWT claims from the API key.
				// T-11: Derive role from scopes instead of hardcoding "user".
				role := "user"
				for _, scope := range apiKey.Scopes {
					if scope == "admin" || scope == "admin:*" {
						role = "admin"
						break
					}
				}
				claims := &auth.RigRunClaims{
					Role:  role,
					Perms: apiKey.Scopes,
				}
				claims.Subject = apiKey.UserID

				ctx := context.WithValue(r.Context(), httputil.ClaimsContextKey, claims)
				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}

			// Parse and verify JWT
			if jwtService == nil {
				writeProblemResponse(w, http.StatusInternalServerError, "urn:rigrun:error:server:internal", "Internal Server Error", "JWT service not configured.")
				return
			}

			claims, err := jwtService.VerifyAccessToken(tokenString)
			if err != nil {
				log.Printf("AUTH_JWT_INVALID | error=%v path=%s", err, r.URL.Path)
				writeProblemResponse(w, http.StatusUnauthorized, "urn:rigrun:error:authentication:invalid", "Invalid Token", "Access token is invalid or expired.")
				return
			}

			// Check revocation
			if revocationSet != nil && revocationSet.IsRevoked(claims.ID) {
				log.Printf("AUTH_JWT_REVOKED | token_id=%s path=%s", claims.ID, r.URL.Path)
				writeProblemResponse(w, http.StatusUnauthorized, "urn:rigrun:error:authentication:token_expired", "Token Revoked", "Access token has been revoked.")
				return
			}

			// Add claims to request context
			ctx := context.WithValue(r.Context(), httputil.ClaimsContextKey, claims)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// RequireScope returns middleware that checks whether the JWT claims contain
// the specified scope in the Perms list.
func RequireScope(scope string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			claims := ClaimsFromContext(r.Context())
			if claims == nil {
				writeProblemResponse(w, http.StatusUnauthorized, "urn:rigrun:error:authentication:missing", "Authentication Required", "No valid authentication credentials in request context.")
				return
			}

			// Check if the required scope is in the perms list
			for _, p := range claims.Perms {
				if p == scope {
					next.ServeHTTP(w, r)
					return
				}
			}

			log.Printf("AUTH_SCOPE_DENIED | required=%s user=%s perms=%v", scope, claims.Subject, claims.Perms)
			writeProblemResponse(w, http.StatusForbidden, "urn:rigrun:error:authorization:insufficient_scope", "Insufficient Permissions", "Token does not have the required scope: "+scope)
		})
	}
}

// RequireScopeOrAdmin returns middleware that passes if the user has the
// specified scope OR has the "admin" role. This is the standard gate for
// sensitive-but-not-admin-only endpoints (e.g. file uploads, tool execution).
//
// Delegates to httputil.RequireScopeOrAdmin so sub-services (fileapi, authapi)
// can use the same logic without importing the server package.
func RequireScopeOrAdmin(scope string) func(http.Handler) http.Handler {
	return httputil.RequireScopeOrAdmin(scope)
}

// RequireMFA returns middleware that rejects requests where the JWT claims
// do not indicate MFA completion (claims.MFA == false).
//
// Delegates to httputil.RequireMFA so sub-services can share the logic.
func RequireMFA() func(http.Handler) http.Handler {
	return httputil.RequireMFA()
}

// ClaimsFromContext extracts *auth.RigRunClaims from the request context.
// Returns nil if no claims are present.
func ClaimsFromContext(ctx context.Context) *auth.RigRunClaims {
	return httputil.ClaimsFromContext(ctx)
}

// isPublicPath checks if the given path is in the public allowlist.
// Supports both exact matches and prefix-based matches for dynamic routes.
func isPublicPath(path string) bool {
	if publicPaths[path] {
		return true
	}
	// Check prefix-based public paths for dynamic routes
	for _, prefix := range publicPathPrefixes {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	return false
}

// TraceMiddleware returns HTTP middleware that generates a unique trace ID for
// each incoming request, stores it in the request context, and sets the
// X-Trace-ID response header.
func TraceMiddleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			traceID := generateTraceID()
			w.Header().Set("X-Trace-ID", traceID)
			ctx := context.WithValue(r.Context(), traceIDContextKey, traceID)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// TraceIDFromContext extracts the trace ID from the request context.
// Returns "" if no trace ID is present.
func TraceIDFromContext(ctx context.Context) string {
	id, _ := ctx.Value(traceIDContextKey).(string)
	return id
}

// generateTraceID returns a 16-character hex string (8 bytes of randomness).
func generateTraceID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		// Fallback: should never happen, but don't panic.
		return "0000000000000000"
	}
	return hex.EncodeToString(b)
}

// writeProblemResponse writes a minimal RFC 7807 problem details response.
func writeProblemResponse(w http.ResponseWriter, status int, problemType, title, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	resp := &ProblemDetails{
		Type:   problemType,
		Title:  title,
		Status: status,
		Detail: detail,
	}
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		log.Printf("AUTH_MIDDLEWARE_ENCODE_ERROR | status=%d err=%v", status, err)
	}
}
