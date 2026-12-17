#!/bin/bash
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

# build_fips.sh - Build RigRun with FIPS 140-2 validated cryptography
# Requires: Go 1.21+, Linux, CGO enabled
#
# Usage: ./scripts/build_fips.sh [output_path]
#
# This script builds RigRun using Go's BoringCrypto experiment, which links
# against a FIPS 140-2 validated version of BoringSSL for all cryptographic
# operations. This ensures that TLS, hashing, signing, and encryption all
# use the validated module.
#
# Requirements:
#   - Linux (BoringCrypto is Linux-only in upstream Go)
#   - CGO enabled (BoringCrypto requires cgo)
#   - Go 1.21+ (GOEXPERIMENT=boringcrypto support)
#
# For Windows FIPS builds, see build_fips.ps1 (requires Microsoft Go fork).

set -euo pipefail

OUTPUT="${1:-rigrun-fips}"
VERSION="${VERSION:-$(git describe --tags --always --dirty 2>/dev/null || echo "dev")}"
BUILD_TIME="$(date -u +%Y-%m-%dT%H:%M:%SZ)"

echo "Building RigRun with FIPS 140-2 (BoringCrypto)..."
echo "  Output: ${OUTPUT}"
echo "  Version: ${VERSION}"

# Verify Linux (BoringCrypto requires Linux)
if [[ "$(uname -s)" != "Linux" ]]; then
    echo "ERROR: FIPS builds require Linux (BoringCrypto is Linux-only)"
    exit 1
fi

# Verify Go version >= 1.21
GO_VERSION=$(go version | grep -oP 'go\K[0-9]+\.[0-9]+')
GO_MAJOR=$(echo "$GO_VERSION" | cut -d. -f1)
GO_MINOR=$(echo "$GO_VERSION" | cut -d. -f2)
if [[ "$GO_MAJOR" -lt 1 ]] || [[ "$GO_MAJOR" -eq 1 && "$GO_MINOR" -lt 21 ]]; then
    echo "ERROR: Go 1.21+ required for GOEXPERIMENT=boringcrypto (found go${GO_VERSION})"
    exit 1
fi

echo "  Go version: go${GO_VERSION}"

# Build with BoringCrypto experiment
GOEXPERIMENT=boringcrypto CGO_ENABLED=1 go build \
    -tags "boringcrypto" \
    -ldflags "-X main.version=${VERSION} -X main.buildTime=${BUILD_TIME} -X main.fipsBuild=true" \
    -o "${OUTPUT}" \
    .

# Verify BoringSSL symbols are present
if go tool nm "${OUTPUT}" 2>/dev/null | grep -qi boring; then
    echo "SUCCESS: BoringCrypto symbols detected"
else
    echo "WARNING: BoringCrypto symbols NOT detected - binary may not be FIPS validated"
fi

echo "Build complete: ${OUTPUT}"
echo "Verify with: go tool nm ${OUTPUT} | grep -i boring"
