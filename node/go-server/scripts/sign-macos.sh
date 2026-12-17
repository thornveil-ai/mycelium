#!/usr/bin/env bash
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

# sign-macos.sh - Sign and notarize a macOS binary with Developer ID
#
# Prerequisites:
#   - Xcode command line tools installed
#   - Valid "Developer ID Application" certificate in Keychain
#   - App Store Connect API key or Apple ID credentials for notarization
#   - App-specific password stored in Keychain (for Apple ID auth)
#
# Environment variables for notarization (one of these auth methods):
#   Method 1 - API Key (recommended for CI):
#     NOTARY_KEY_ID      - App Store Connect API Key ID
#     NOTARY_ISSUER_ID   - App Store Connect Issuer ID
#     NOTARY_KEY_PATH    - Path to .p8 private key file
#
#   Method 2 - Apple ID:
#     NOTARY_APPLE_ID    - Apple ID email
#     NOTARY_TEAM_ID     - Developer Team ID
#     NOTARY_PASSWORD     - App-specific password (or @keychain:profile-name)

set -euo pipefail

usage() {
    echo "Usage: $0 -b <binary_path> -i <signing_identity> [-e <entitlements>]"
    echo ""
    echo "Options:"
    echo "  -b  Path to the binary to sign"
    echo "  -i  Signing identity (e.g., 'Developer ID Application: Your Name (TEAMID)')"
    echo "  -e  Path to entitlements plist (optional)"
    echo "  -h  Show this help"
    exit 1
}

BINARY_PATH=""
SIGNING_IDENTITY=""
ENTITLEMENTS=""

while getopts "b:i:e:h" opt; do
    case $opt in
        b) BINARY_PATH="$OPTARG" ;;
        i) SIGNING_IDENTITY="$OPTARG" ;;
        e) ENTITLEMENTS="$OPTARG" ;;
        h) usage ;;
        *) usage ;;
    esac
done

if [[ -z "$BINARY_PATH" || -z "$SIGNING_IDENTITY" ]]; then
    echo "ERROR: -b and -i are required."
    usage
fi

if [[ ! -f "$BINARY_PATH" ]]; then
    echo "ERROR: Binary not found: $BINARY_PATH"
    exit 1
fi

echo "=== RigRun macOS Code Signing ==="
echo "Binary:   $BINARY_PATH"
echo "Identity: $SIGNING_IDENTITY"
echo ""

# ---- Step 1: Sign with hardened runtime ----
echo ">>> Signing binary with hardened runtime..."
CODESIGN_ARGS=(
    --force
    --timestamp                # Secure timestamp from Apple
    --options runtime          # Hardened runtime (required for notarization)
    --sign "$SIGNING_IDENTITY"
)

if [[ -n "$ENTITLEMENTS" ]]; then
    CODESIGN_ARGS+=(--entitlements "$ENTITLEMENTS")
    echo "    Using entitlements: $ENTITLEMENTS"
fi

CODESIGN_ARGS+=("$BINARY_PATH")

codesign "${CODESIGN_ARGS[@]}"
echo "    Signing succeeded."

# ---- Step 2: Verify signature ----
echo ""
echo ">>> Verifying code signature..."
codesign --verify --verbose=2 "$BINARY_PATH"
echo "    Signature is valid."

# ---- Step 3: Create ZIP for notarization ----
echo ""
echo ">>> Creating ZIP archive for notarization..."
BINARY_NAME=$(basename "$BINARY_PATH")
ZIP_PATH="${BINARY_PATH}.zip"
ditto -c -k --keepParent "$BINARY_PATH" "$ZIP_PATH"
echo "    Created: $ZIP_PATH"

# ---- Step 4: Submit for notarization ----
echo ""
echo ">>> Submitting for notarization..."
NOTARY_ARGS=("xcrun" "notarytool" "submit" "$ZIP_PATH" "--wait")

if [[ -n "${NOTARY_KEY_ID:-}" && -n "${NOTARY_ISSUER_ID:-}" && -n "${NOTARY_KEY_PATH:-}" ]]; then
    echo "    Using API Key authentication"
    NOTARY_ARGS+=(
        --key "$NOTARY_KEY_PATH"
        --key-id "$NOTARY_KEY_ID"
        --issuer "$NOTARY_ISSUER_ID"
    )
elif [[ -n "${NOTARY_APPLE_ID:-}" && -n "${NOTARY_TEAM_ID:-}" ]]; then
    echo "    Using Apple ID authentication"
    NOTARY_ARGS+=(
        --apple-id "$NOTARY_APPLE_ID"
        --team-id "$NOTARY_TEAM_ID"
        --password "${NOTARY_PASSWORD:-@keychain:rigrun-notary}"
    )
else
    echo "ERROR: No notarization credentials configured."
    echo "Set NOTARY_KEY_ID/NOTARY_ISSUER_ID/NOTARY_KEY_PATH (API key)"
    echo "  or NOTARY_APPLE_ID/NOTARY_TEAM_ID/NOTARY_PASSWORD (Apple ID)"
    exit 1
fi

"${NOTARY_ARGS[@]}"
echo "    Notarization succeeded."

# ---- Step 5: Staple the notarization ticket ----
echo ""
echo ">>> Stapling notarization ticket..."
xcrun stapler staple "$BINARY_PATH"
echo "    Stapled."

# ---- Step 6: Final assessment ----
echo ""
echo ">>> Running Gatekeeper assessment..."
spctl --assess --type execute --verbose=2 "$BINARY_PATH"
echo "    Assessment passed."

# Clean up zip
rm -f "$ZIP_PATH"

echo ""
echo "=== Signing and notarization complete ==="
echo "Binary is signed, notarized, and stapled: $BINARY_PATH"
