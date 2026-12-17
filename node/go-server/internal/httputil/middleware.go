// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package httputil

import (
	"log"
	"net/http"
)

// RequireScopeOrAdmin returns middleware that checks whether the JWT claims
// contain the specified scope OR the user has the "admin" role.
//
// This is a less restrictive variant of RequireScope: admin users bypass scope
// checks so they can always access protected resources. Non-admin users must
// hold the explicit scope in their Perms list.
func RequireScopeOrAdmin(scope string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			claims := ClaimsFromContext(r.Context())
			if claims == nil {
				WriteProblem(w, &ProblemDetails{
					Type:   "urn:rigrun:error:authentication:missing",
					Title:  "Authentication Required",
					Status: http.StatusUnauthorized,
					Detail: "No valid authentication credentials in request context.",
				})
				return
			}

			// Admin role bypasses scope checks.
			if claims.Role == "admin" {
				next.ServeHTTP(w, r)
				return
			}

			// Check if the required scope is in the perms list.
			for _, p := range claims.Perms {
				if p == scope {
					next.ServeHTTP(w, r)
					return
				}
			}

			log.Printf("AUTH_SCOPE_DENIED | required=%s user=%s role=%s perms=%v", scope, claims.Subject, claims.Role, claims.Perms)
			WriteProblem(w, ProblemAuthorizationInsufficientScope(scope))
		})
	}
}

// RequireMFA returns middleware that checks whether the JWT claims indicate
// the user completed multi-factor authentication (claims.MFA == true).
//
// This is applied to sensitive operations per DoD STIG IA-2(1):
//   - Admin configuration changes
//   - API key management (create/revoke)
//   - Password changes
//   - MFA enrollment and disablement
//
// Returns 403 with RFC 7807 type urn:rigrun:error:authorization:mfa_required
// when MFA has not been verified for the current session.
func RequireMFA() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			claims := ClaimsFromContext(r.Context())
			if claims == nil {
				WriteProblem(w, &ProblemDetails{
					Type:   "urn:rigrun:error:authentication:missing",
					Title:  "Authentication Required",
					Status: http.StatusUnauthorized,
					Detail: "No valid authentication credentials in request context.",
				})
				return
			}

			if !claims.MFA {
				log.Printf("AUTH_MFA_REQUIRED | user=%s path=%s", claims.Subject, r.URL.Path)
				WriteProblem(w, &ProblemDetails{
					Type:   "urn:rigrun:error:authorization:mfa_required",
					Title:  "MFA Required",
					Status: http.StatusForbidden,
					Detail: "This operation requires multi-factor authentication. Complete MFA verification and retry.",
				})
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}
