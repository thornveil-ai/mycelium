// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// AU-2: Tool Execution Audit Logging Bridge
//
// This file bridges tool execution events into the security audit system.
// It implements tools.AuditLoggerInterface without importing the tools package
// to avoid import cycles (tools/web.go already imports security).

package security

import (
	"fmt"
	"strings"
	"time"
)

// ToolAuditAdapter bridges tool execution events into the security audit system.
// Implements tools.AuditLoggerInterface (verified structurally, not via import).
type ToolAuditAdapter struct {
	auditLogger *AuditLogger
}

// NewToolAuditAdapter creates a new adapter that logs tool executions to the audit system.
func NewToolAuditAdapter(logger *AuditLogger) *ToolAuditAdapter {
	return &ToolAuditAdapter{auditLogger: logger}
}

// LogToolExecution converts tool execution parameters into an AuditEvent and logs it.
// This method signature matches tools.AuditLoggerInterface to satisfy the interface
// structurally (Go structural typing) without requiring an import of the tools package.
func (a *ToolAuditAdapter) LogToolExecution(
	timestamp time.Time,
	toolName string,
	sessionID string,
	userID string,
	approved bool,
	success bool,
	errMsg string,
	duration time.Duration,
	riskLevel string,
	paramKeys []string,
) {
	if a.auditLogger == nil {
		return
	}

	// Build description
	description := fmt.Sprintf("Tool '%s' executed: approved=%v success=%v",
		toolName, approved, success)

	// Build metadata
	metadata := map[string]string{
		"tool_name":  toolName,
		"risk_level": riskLevel,
		"duration":   duration.String(),
		"approved":   fmt.Sprintf("%v", approved),
	}
	if len(paramKeys) > 0 {
		metadata["param_keys"] = strings.Join(paramKeys, ",")
	}
	if errMsg != "" {
		metadata["error"] = errMsg
	}

	auditEvent := AuditEvent{
		Timestamp: timestamp,
		EventType: "TOOL_EXECUTION",
		SessionID: sessionID,
		UserID:    userID,
		Success:   success,
		Error:     errMsg,
		Metadata:  metadata,
		Query:     description,
	}

	// Log to audit system; errors are handled by the AuditLogger itself (AU-5).
	// We intentionally ignore the error here because the AuditLogger's own
	// failure handling (circuit breaker, callbacks) manages AU-5 compliance.
	_ = a.auditLogger.Log(auditEvent)
}
