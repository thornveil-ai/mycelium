#!/usr/bin/env bash
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

# build-deb.sh - Build a .deb package for RigRun
#
# Usage: ./build-deb.sh -v <version> [-b <binary_path>] [-o <output_dir>]

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
PROJECT_ROOT="$(dirname "$SCRIPT_DIR")"
VERSION=""
BINARY_PATH="${PROJECT_ROOT}/dist/linux-amd64/rigrun"
OUTPUT_DIR="${PROJECT_ROOT}/dist"
ARCH="amd64"

usage() {
    echo "Usage: $0 -v <version> [-b <binary_path>] [-o <output_dir>]"
    echo ""
    echo "Options:"
    echo "  -v  Package version (required, e.g., 1.0.0)"
    echo "  -b  Path to compiled rigrun binary (default: dist/linux-amd64/rigrun)"
    echo "  -o  Output directory for .deb file (default: dist/)"
    exit 1
}

while getopts "v:b:o:h" opt; do
    case $opt in
        v) VERSION="$OPTARG" ;;
        b) BINARY_PATH="$OPTARG" ;;
        o) OUTPUT_DIR="$OPTARG" ;;
        h) usage ;;
        *) usage ;;
    esac
done

if [[ -z "$VERSION" ]]; then
    echo "ERROR: Version is required."
    usage
fi

if [[ ! -f "$BINARY_PATH" ]]; then
    echo "ERROR: Binary not found: $BINARY_PATH"
    exit 1
fi

PKG_NAME="rigrun_${VERSION}_${ARCH}"
BUILD_DIR="${OUTPUT_DIR}/${PKG_NAME}"

echo "=== RigRun .deb Package Builder ==="
echo "Version:  $VERSION"
echo "Binary:   $BINARY_PATH"
echo "Output:   $OUTPUT_DIR"
echo ""

# Clean previous build
rm -rf "$BUILD_DIR"

# Create directory structure
echo ">>> Creating package structure..."
mkdir -p "$BUILD_DIR/DEBIAN"
mkdir -p "$BUILD_DIR/usr/bin"
mkdir -p "$BUILD_DIR/usr/share/rigrun"
mkdir -p "$BUILD_DIR/usr/share/doc/rigrun"
mkdir -p "$BUILD_DIR/usr/share/man/man1"

# Copy DEBIAN control files
echo ">>> Copying control files..."
cp "${PROJECT_ROOT}/build/linux/debian/control" "$BUILD_DIR/DEBIAN/control"

# Update version in control file
sed -i "s/^Version:.*/Version: ${VERSION}/" "$BUILD_DIR/DEBIAN/control"

# Copy postinst
cp "${PROJECT_ROOT}/build/linux/debian/postinst" "$BUILD_DIR/DEBIAN/postinst"
chmod 755 "$BUILD_DIR/DEBIAN/postinst"

# Copy binary
echo ">>> Copying binary..."
cp "$BINARY_PATH" "$BUILD_DIR/usr/bin/rigrun"
chmod 755 "$BUILD_DIR/usr/bin/rigrun"

# Copy example config
if [[ -f "${PROJECT_ROOT}/config.example.toml" ]]; then
    echo ">>> Copying example config..."
    cp "${PROJECT_ROOT}/config.example.toml" "$BUILD_DIR/usr/share/rigrun/config.example.toml"
    chmod 644 "$BUILD_DIR/usr/share/rigrun/config.example.toml"
fi

# Copy man page if it exists
if [[ -f "${PROJECT_ROOT}/docs/rigrun.1" ]]; then
    echo ">>> Copying man page..."
    cp "${PROJECT_ROOT}/docs/rigrun.1" "$BUILD_DIR/usr/share/man/man1/rigrun.1"
    chmod 644 "$BUILD_DIR/usr/share/man/man1/rigrun.1"
    gzip -9 "$BUILD_DIR/usr/share/man/man1/rigrun.1"
fi

# Copy copyright/license
if [[ -f "${PROJECT_ROOT}/LICENSE" ]]; then
    cp "${PROJECT_ROOT}/LICENSE" "$BUILD_DIR/usr/share/doc/rigrun/copyright"
    chmod 644 "$BUILD_DIR/usr/share/doc/rigrun/copyright"
fi

# Calculate installed size (in KB)
INSTALLED_SIZE=$(du -sk "$BUILD_DIR" | cut -f1)
echo "Installed-Size: ${INSTALLED_SIZE}" >> "$BUILD_DIR/DEBIAN/control"

# Build the package
echo ""
echo ">>> Building .deb package..."
DEB_PATH="${OUTPUT_DIR}/${PKG_NAME}.deb"
dpkg-deb --build --root-owner-group "$BUILD_DIR" "$DEB_PATH"

# Clean up build directory
rm -rf "$BUILD_DIR"

# Verify
echo ""
echo ">>> Package info:"
dpkg-deb --info "$DEB_PATH"

echo ""
echo "=== Build Complete ==="
echo "Package: $DEB_PATH"
echo "Install: sudo dpkg -i $DEB_PATH"
