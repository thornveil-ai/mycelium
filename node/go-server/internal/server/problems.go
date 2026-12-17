// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package server

import "github.com/jeranaias/mycelium/internal/httputil"

// ProblemDetails is a type alias for httputil.ProblemDetails.
// Existing server code continues to use this name; extracted services
// import httputil directly.
type ProblemDetails = httputil.ProblemDetails

// Re-export factory functions so existing handler code compiles unchanged.
// Extracted services should import httputil directly.
var (
	ProblemAuthenticationMissing        = httputil.ProblemAuthenticationMissing
	ProblemAuthenticationInvalid        = httputil.ProblemAuthenticationInvalid
	ProblemAuthenticationTokenExpired   = httputil.ProblemAuthenticationTokenExpired
	ProblemAuthenticationRefreshExpired = httputil.ProblemAuthenticationRefreshExpired

	ProblemAuthorizationInsufficientScope  = httputil.ProblemAuthorizationInsufficientScope
	ProblemAuthorizationClassificationBlock = httputil.ProblemAuthorizationClassificationBlock
	ProblemAuthorizationLockout            = httputil.ProblemAuthorizationLockout

	ProblemValidationInvalidBody      = httputil.ProblemValidationInvalidBody
	ProblemValidationInvalidParameter = httputil.ProblemValidationInvalidParameter
	ProblemValidationBodyTooLarge     = httputil.ProblemValidationBodyTooLarge
	ProblemValidationMessageTooLong   = httputil.ProblemValidationMessageTooLong

	ProblemResourceNotFound = httputil.ProblemResourceNotFound
	ProblemResourceConflict = httputil.ProblemResourceConflict
	ProblemResourceGone     = httputil.ProblemResourceGone

	ProblemRateLimitExceeded = httputil.ProblemRateLimitExceeded

	ProblemModelNotFound = httputil.ProblemModelNotFound
	ProblemModelNotReady = httputil.ProblemModelNotReady

	ProblemInferenceTimeout        = httputil.ProblemInferenceTimeout
	ProblemInferenceContextExceeded = httputil.ProblemInferenceContextExceeded

	ProblemServerInternal    = httputil.ProblemServerInternal
	ProblemServerUnavailable = httputil.ProblemServerUnavailable
)
