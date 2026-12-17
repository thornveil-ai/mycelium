// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package access provides role-based access control and account lockout.
//
// This file implements AC-7 (Unsuccessful Logon Attempts).
package access

// This file re-exports lockout types and functions from the parent
// security package for backward compatibility during migration.
//
// The actual implementation remains in security/lockout.go.
