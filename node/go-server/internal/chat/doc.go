// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package chat provides the Stage 7 conversation and message engine for RigRun.
//
// It supports:
//   - Branching message trees (parent_id based)
//   - User-scoped access control (AC-3)
//   - Soft-delete with audit logging (AU-3)
//   - Cursor-based pagination
//   - Per-token cost tracking
//   - Input validation
package chat
