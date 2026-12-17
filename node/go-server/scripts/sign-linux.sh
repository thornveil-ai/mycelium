#!/usr/bin/env bash
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

# sign-linux.sh - Create GPG detached signature for a Linux binary
#
# KEY MANAGEMENT:
#   - Generate a dedicated signing key:
#       gpg --full-generate-key  (RSA 4096, no expiry or long expiry)
#   - Export the public key for distribution:
#       gpg --armor --export "RigRun Signing Key" > rigrun-signing-key.asc
#   - Users verify with:
#       gpg --import rigrun-signing-key.asc
#       gpg --verify rigrun.sig rigrun
#
#   For CI/CD:
#   - Store the private key in a secrets manager (e.g., GitHub Secrets, Vault)
#   - Import at build time:
#       echo "$GPG_PRIVATE_KEY" | gpg --batch --import
#   - Set GPG_KEY_ID environment variable
#
# Environment variables:
#   GPG_KEY_ID  - Key ID or email of the signing key (required)

set -euo pipefail

usage() {
    echo "Usage: $0 -b <binary_path> [-k <key_id>]"
    echo ""
    echo "Options:"
    echo "  -b  Path to the binary to sign"
    echo "  -k  GPG key ID or email (overrides GPG_KEY_ID env var)"
    echo "  -h  Show this help"
    exit 1
}

BINARY_PATH=""
KEY_ID="${GPG_KEY_ID:-}"

while getopts "b:k:h" opt; do
    case $opt in
        b) BINARY_PATH="$OPTARG" ;;
        k) KEY_ID="$OPTARG" ;;
        h) usage ;;
        *) usage ;;
    esac
done

if [[ -z "$BINARY_PATH" ]]; then
    echo "ERROR: -b is required."
    usage
fi

if [[ ! -f "$BINARY_PATH" ]]; then
    echo "ERROR: Binary not found: $BINARY_PATH"
    exit 1
fi

if [[ -z "$KEY_ID" ]]; then
    echo "ERROR: No GPG key specified. Set GPG_KEY_ID or use -k."
    exit 1
fi

SIG_PATH="${BINARY_PATH}.sig"

echo "=== RigRun Linux GPG Signing ==="
echo "Binary: $BINARY_PATH"
echo "Key ID: $KEY_ID"
echo "Output: $SIG_PATH"
echo ""

# ---- Step 1: Create detached signature ----
echo ">>> Creating detached GPG signature..."
gpg \
    --batch \
    --yes \
    --local-user "$KEY_ID" \
    --armor \
    --detach-sign \
    --output "$SIG_PATH" \
    "$BINARY_PATH"

echo "    Signature created: $SIG_PATH"

# ---- Step 2: Verify signature ----
echo ""
echo ">>> Verifying signature..."
gpg --verify "$SIG_PATH" "$BINARY_PATH"
echo "    Verification succeeded."

# ---- Step 3: Display signature info ----
echo ""
echo ">>> Signature details:"
gpg --list-packets "$SIG_PATH" 2>/dev/null | head -20

echo ""
echo "=== Signing complete ==="
echo "Distribute both files together:"
echo "  $BINARY_PATH"
echo "  $SIG_PATH"
echo ""
echo "Users can verify with:"
echo "  gpg --verify $(basename "$SIG_PATH") $(basename "$BINARY_PATH")"
