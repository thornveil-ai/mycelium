// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package httputil

import "fmt"

// ProblemDetails implements RFC 7807 Problem Details for HTTP APIs.
type ProblemDetails struct {
	Type     string `json:"type"`
	Title    string `json:"title"`
	Status   int    `json:"status"`
	Detail   string `json:"detail,omitempty"`
	Instance string `json:"instance,omitempty"`
	TraceID  string `json:"trace_id,omitempty"`
}

// Error implements the error interface.
func (p *ProblemDetails) Error() string { return p.Title }

// ============================================================================
// AUTHENTICATION ERRORS (401)
// ============================================================================

// ProblemAuthenticationMissing returns a problem when authentication credentials are missing.
func ProblemAuthenticationMissing() *ProblemDetails {
	return &ProblemDetails{
		Type:   "urn:rigrun:error:authentication:missing",
		Title:  "Authentication Required",
		Status: 401,
		Detail: "No authentication credentials provided. Include a valid API key in the Authorization header.",
	}
}

// ProblemAuthenticationInvalid returns a problem when authentication credentials are invalid.
func ProblemAuthenticationInvalid(remainingAttempts int) *ProblemDetails {
	return &ProblemDetails{
		Type:   "urn:rigrun:error:authentication:invalid",
		Title:  "Invalid Credentials",
		Status: 401,
		Detail: fmt.Sprintf("Authentication failed. Remaining attempts: %d", remainingAttempts),
	}
}

// ProblemAuthenticationTokenExpired returns a problem when the access token has expired.
func ProblemAuthenticationTokenExpired() *ProblemDetails {
	return &ProblemDetails{
		Type:   "urn:rigrun:error:authentication:token_expired",
		Title:  "Token Expired",
		Status: 401,
		Detail: "Access token has expired. Refresh your token or re-authenticate.",
	}
}

// ProblemAuthenticationRefreshExpired returns a problem when the refresh token has expired.
func ProblemAuthenticationRefreshExpired() *ProblemDetails {
	return &ProblemDetails{
		Type:   "urn:rigrun:error:authentication:refresh_expired",
		Title:  "Refresh Token Expired",
		Status: 401,
		Detail: "Refresh token has expired. You must re-authenticate.",
	}
}

// ============================================================================
// AUTHORIZATION ERRORS (403)
// ============================================================================

// ProblemAuthorizationInsufficientScope returns a problem when the token lacks required scopes.
func ProblemAuthorizationInsufficientScope(required string) *ProblemDetails {
	return &ProblemDetails{
		Type:   "urn:rigrun:error:authorization:insufficient_scope",
		Title:  "Insufficient Permissions",
		Status: 403,
		Detail: fmt.Sprintf("Token does not have the required scope: %s", required),
	}
}

// ProblemAuthorizationClassificationBlock returns a problem when classification level prevents access.
func ProblemAuthorizationClassificationBlock(level string) *ProblemDetails {
	return &ProblemDetails{
		Type:   "urn:rigrun:error:authorization:classification_block",
		Title:  "Classification Block",
		Status: 403,
		Detail: fmt.Sprintf("Request blocked due to classification level: %s. Classified data cannot be sent to cloud services.", level),
	}
}

// ProblemAuthorizationLockout returns a problem when an account is locked due to failed attempts.
func ProblemAuthorizationLockout(username string) *ProblemDetails {
	return &ProblemDetails{
		Type:   "urn:rigrun:error:authorization:lockout",
		Title:  "Account Locked",
		Status: 403,
		Detail: fmt.Sprintf("Account '%s' has been locked due to too many failed authentication attempts. Contact an administrator.", username),
	}
}

// ============================================================================
// VALIDATION ERRORS (400/413)
// ============================================================================

// ProblemValidationInvalidBody returns a problem when the request body is malformed.
func ProblemValidationInvalidBody(err error) *ProblemDetails {
	return &ProblemDetails{
		Type:   "urn:rigrun:error:validation:invalid_body",
		Title:  "Invalid Request Body",
		Status: 400,
		Detail: "Request body is malformed or contains invalid JSON.",
	}
}

// ProblemValidationInvalidParameter returns a problem when a parameter is invalid.
func ProblemValidationInvalidParameter(param, reason string) *ProblemDetails {
	return &ProblemDetails{
		Type:   "urn:rigrun:error:validation:invalid_parameter",
		Title:  "Invalid Parameter",
		Status: 400,
		Detail: fmt.Sprintf("Parameter '%s' is invalid: %s", param, reason),
	}
}

// ProblemValidationBodyTooLarge returns a problem when the request body exceeds the size limit.
func ProblemValidationBodyTooLarge(maxBytes int64) *ProblemDetails {
	return &ProblemDetails{
		Type:   "urn:rigrun:error:validation:body_too_large",
		Title:  "Request Body Too Large",
		Status: 413,
		Detail: fmt.Sprintf("Request body exceeds maximum size of %d bytes.", maxBytes),
	}
}

// ProblemValidationMessageTooLong returns a problem when a message exceeds the length limit.
func ProblemValidationMessageTooLong(maxLen int) *ProblemDetails {
	return &ProblemDetails{
		Type:   "urn:rigrun:error:validation:message_too_long",
		Title:  "Message Too Long",
		Status: 400,
		Detail: fmt.Sprintf("Message exceeds maximum length of %d characters.", maxLen),
	}
}

// ============================================================================
// RESOURCE ERRORS (404/409/410)
// ============================================================================

// ProblemResourceNotFound returns a problem when a resource cannot be found.
func ProblemResourceNotFound(resource, id string) *ProblemDetails {
	return &ProblemDetails{
		Type:   "urn:rigrun:error:resource:not_found",
		Title:  "Resource Not Found",
		Status: 404,
		Detail: fmt.Sprintf("%s with id '%s' not found.", resource, id),
	}
}

// ProblemResourceConflict returns a problem when a resource conflict occurs.
func ProblemResourceConflict(detail string) *ProblemDetails {
	return &ProblemDetails{
		Type:   "urn:rigrun:error:resource:conflict",
		Title:  "Resource Conflict",
		Status: 409,
		Detail: detail,
	}
}

// ProblemResourceGone returns a problem when a resource has been permanently deleted.
func ProblemResourceGone(resource, id string) *ProblemDetails {
	return &ProblemDetails{
		Type:   "urn:rigrun:error:resource:gone",
		Title:  "Resource Gone",
		Status: 410,
		Detail: fmt.Sprintf("%s with id '%s' has been permanently deleted.", resource, id),
	}
}

// ============================================================================
// RATE LIMITING ERRORS (429)
// ============================================================================

// ProblemRateLimitExceeded returns a problem when rate limit is exceeded.
func ProblemRateLimitExceeded(retryAfter int) *ProblemDetails {
	return &ProblemDetails{
		Type:   "urn:rigrun:error:rate_limit:exceeded",
		Title:  "Rate Limit Exceeded",
		Status: 429,
		Detail: fmt.Sprintf("Rate limit exceeded. Retry after %d seconds.", retryAfter),
	}
}

// ============================================================================
// MODEL ERRORS (404/503)
// ============================================================================

// ProblemModelNotFound returns a problem when a requested model doesn't exist.
func ProblemModelNotFound(modelID string) *ProblemDetails {
	return &ProblemDetails{
		Type:   "urn:rigrun:error:model:not_found",
		Title:  "Model Not Found",
		Status: 404,
		Detail: fmt.Sprintf("Model '%s' not found. Check available models at /v1/models.", modelID),
	}
}

// ProblemModelNotReady returns a problem when a model is not ready for inference.
func ProblemModelNotReady(modelID string) *ProblemDetails {
	return &ProblemDetails{
		Type:   "urn:rigrun:error:model:not_ready",
		Title:  "Model Not Ready",
		Status: 503,
		Detail: fmt.Sprintf("Model '%s' is loading or unavailable. Try again later.", modelID),
	}
}

// ============================================================================
// INFERENCE ERRORS (400/504)
// ============================================================================

// ProblemInferenceTimeout returns a problem when inference times out.
func ProblemInferenceTimeout() *ProblemDetails {
	return &ProblemDetails{
		Type:   "urn:rigrun:error:inference:timeout",
		Title:  "Inference Timeout",
		Status: 504,
		Detail: "Request timed out waiting for inference. The model may be overloaded or the query too complex.",
	}
}

// ProblemInferenceContextExceeded returns a problem when context length is exceeded.
func ProblemInferenceContextExceeded(maxTokens int) *ProblemDetails {
	return &ProblemDetails{
		Type:   "urn:rigrun:error:inference:context_exceeded",
		Title:  "Context Length Exceeded",
		Status: 400,
		Detail: fmt.Sprintf("Request exceeds maximum context length of %d tokens. Reduce message count or length.", maxTokens),
	}
}

// ============================================================================
// SERVER ERRORS (500/503)
// ============================================================================

// ProblemServerInternal returns a problem for internal server errors.
// IL5 SECURITY: Does not leak error details in production.
func ProblemServerInternal(err error) *ProblemDetails {
	return &ProblemDetails{
		Type:   "urn:rigrun:error:server:internal",
		Title:  "Internal Server Error",
		Status: 500,
		Detail: "An internal error occurred. Please try again later.",
	}
}

// ProblemServerUnavailable returns a problem when the server is unavailable.
func ProblemServerUnavailable(reason string) *ProblemDetails {
	return &ProblemDetails{
		Type:   "urn:rigrun:error:server:unavailable",
		Title:  "Service Unavailable",
		Status: 503,
		Detail: fmt.Sprintf("Service temporarily unavailable: %s", reason),
	}
}
