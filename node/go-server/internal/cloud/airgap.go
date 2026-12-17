// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
// SPDX-License-Identifier: LicenseRef-Proprietary

//go:build airgap

package cloud

import (
	"errors"

	"github.com/jeranaias/mycelium/internal/offline"
)

func init() {
	offline.SetOfflineMode(true)
}

// ErrAirgapMode is returned by all cloud operations when built with the
// airgap build tag. This provides a compile-time guarantee that cloud
// connectivity is stripped from air-gapped deployments.
var ErrAirgapMode = errors.New("cloud operations disabled: built with airgap tag (NIST SC-7)")

// AirgapMode is true when the binary is compiled with -tags airgap.
const AirgapMode = true
