// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
// SPDX-License-Identifier: LicenseRef-Proprietary

//go:build !airgap

package cloud

import "errors"

// AirgapMode is false in standard builds.
const AirgapMode = false

// ErrAirgapMode is defined but never returned in standard builds.
// The AirgapMode const is false, so the guard checks are dead code
// that the compiler can eliminate.
var ErrAirgapMode = errors.New("cloud operations disabled: built with airgap tag (NIST SC-7)")
