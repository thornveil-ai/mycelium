// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package auth

import (
	"crypto/sha256"
	"fmt"
	"log"
)

// Notifier sends password-related notifications. Implementations range from
// a simple log-only stub (LogNotifier) to a full SMTP transport.
type Notifier interface {
	// SendPasswordReset delivers a password reset token to the given email.
	SendPasswordReset(email, token string) error
}

// LogNotifier is the default Notifier that logs reset requests instead of
// sending actual emails. Suitable for development and testing.
type LogNotifier struct{}

// SendPasswordReset logs the reset token. In production, replace LogNotifier
// with an SMTP-backed implementation.
func (n *LogNotifier) SendPasswordReset(email, token string) error {
	redacted := redactToken(token)
	log.Printf("PASSWORD_RESET_NOTIFICATION | email=%s token=%s (log-only, no email sent)", email, redacted)
	return nil
}

// redactToken returns a redacted representation of a token, showing only the last 4 characters.
func redactToken(token string) string {
	if len(token) <= 4 {
		return "****"
	}
	hash := sha256.Sum256([]byte(token))
	return fmt.Sprintf("sha256:%x...%s", hash[:4], token[len(token)-4:])
}
