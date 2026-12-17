#!/usr/bin/env bash
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

# build-rpm.sh - Build an .rpm package for RigRun
#
# Usage: ./build-rpm.sh -v <version> [-o <output_dir>]
#
# Prerequisites: rpmbuild, golang >= 1.21

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
PROJECT_ROOT="$(dirname "$SCRIPT_DIR")"
VERSION=""
OUTPUT_DIR="${PROJECT_ROOT}/dist"

usage() {
    echo "Usage: $0 -v <version> [-o <output_dir>]"
    echo ""
    echo "Options:"
    echo "  -v  Package version (required, e.g., 1.0.0)"
    echo "  -o  Output directory for .rpm file (default: dist/)"
    exit 1
}

while getopts "v:o:h" opt; do
    case $opt in
        v) VERSION="$OPTARG" ;;
        o) OUTPUT_DIR="$OPTARG" ;;
        h) usage ;;
        *) usage ;;
    esac
done

if [[ -z "$VERSION" ]]; then
    echo "ERROR: Version is required."
    usage
fi

echo "=== RigRun .rpm Package Builder ==="
echo "Version: $VERSION"
echo "Output:  $OUTPUT_DIR"
echo ""

# Set up rpmbuild directory structure
RPMBUILD_DIR="${OUTPUT_DIR}/rpmbuild"
rm -rf "$RPMBUILD_DIR"
mkdir -p "$RPMBUILD_DIR"/{BUILD,RPMS,SOURCES,SPECS,SRPMS}

# Create source tarball
echo ">>> Creating source tarball..."
TARBALL_NAME="rigrun-${VERSION}"
TARBALL_DIR=$(mktemp -d)
mkdir -p "$TARBALL_DIR/$TARBALL_NAME"

# Copy source files needed for build
cp -r "$PROJECT_ROOT"/*.go "$TARBALL_DIR/$TARBALL_NAME/" 2>/dev/null || true
cp -r "$PROJECT_ROOT"/go.mod "$PROJECT_ROOT"/go.sum "$TARBALL_DIR/$TARBALL_NAME/"
cp -r "$PROJECT_ROOT"/internal "$TARBALL_DIR/$TARBALL_NAME/"
cp -r "$PROJECT_ROOT"/cmd "$TARBALL_DIR/$TARBALL_NAME/" 2>/dev/null || true
cp "$PROJECT_ROOT"/config.example.toml "$TARBALL_DIR/$TARBALL_NAME/" 2>/dev/null || true
cp "$PROJECT_ROOT"/LICENSE "$TARBALL_DIR/$TARBALL_NAME/" 2>/dev/null || true
if [[ -d "$PROJECT_ROOT/docs" ]]; then
    cp -r "$PROJECT_ROOT"/docs "$TARBALL_DIR/$TARBALL_NAME/"
fi

tar -czf "$RPMBUILD_DIR/SOURCES/${TARBALL_NAME}.tar.gz" -C "$TARBALL_DIR" "$TARBALL_NAME"
rm -rf "$TARBALL_DIR"

echo "    Tarball: $RPMBUILD_DIR/SOURCES/${TARBALL_NAME}.tar.gz"

# Copy and update spec file
echo ">>> Preparing spec file..."
SPEC_FILE="$RPMBUILD_DIR/SPECS/rigrun.spec"
cp "$PROJECT_ROOT/build/linux/rigrun.spec" "$SPEC_FILE"
sed -i "s/^Version:.*/Version:        ${VERSION}/" "$SPEC_FILE"

# Build RPM
echo ""
echo ">>> Building RPM..."
rpmbuild \
    --define "_topdir $RPMBUILD_DIR" \
    -ba "$SPEC_FILE"

# Copy output RPM to dist
echo ""
echo ">>> Collecting output..."
find "$RPMBUILD_DIR/RPMS" -name "*.rpm" -exec cp {} "$OUTPUT_DIR/" \;

RPM_FILE=$(find "$OUTPUT_DIR" -maxdepth 1 -name "rigrun-${VERSION}*.rpm" | head -1)

if [[ -n "$RPM_FILE" ]]; then
    echo ""
    echo ">>> Package info:"
    rpm -qip "$RPM_FILE" 2>/dev/null || echo "(rpm query not available)"
    echo ""
    echo "=== Build Complete ==="
    echo "Package: $RPM_FILE"
    echo "Install: sudo rpm -i $RPM_FILE"
    echo "    or:  sudo dnf install $RPM_FILE"
else
    echo "WARNING: RPM file not found in output directory."
    echo "Check $RPMBUILD_DIR/RPMS/ for output."
fi
