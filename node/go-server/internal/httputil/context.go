// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package httputil

import (
	"context"
	"net/http"

	"github.com/jeranaias/mycelium/internal/auth"
)

// contextKey is a private type for context keys to avoid collisions.
type contextKey int

const (
	// ClaimsContextKey is the context key for storing JWT claims.
	ClaimsContextKey contextKey = iota
)

// WithClaims returns a new context with the given claims attached.
func WithClaims(ctx context.Context, claims *auth.RigRunClaims) context.Context {
	return context.WithValue(ctx, ClaimsContextKey, claims)
}

// ClaimsFromContext extracts JWT claims from the request context.
func ClaimsFromContext(ctx context.Context) *auth.RigRunClaims {
	claims, _ := ctx.Value(ClaimsContextKey).(*auth.RigRunClaims)
	return claims
}

// GetUserID extracts the user ID from the request context.
// Returns "anonymous" if no claims are present.
func GetUserID(r *http.Request) string {
	if claims := ClaimsFromContext(r.Context()); claims != nil && claims.Subject != "" {
		return claims.Subject
	}
	return "anonymous"
}
