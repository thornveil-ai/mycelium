#!/usr/bin/env bash
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
# SPDX-License-Identifier: LicenseRef-Proprietary
#
# install.sh: install mycelium-node on Linux or macOS.
#
# Usage:
#   curl -sSL https://get.mycelium.io | bash       (future: hosted install)
#   bash install.sh                                (run from the repo)
#   bash install.sh --no-init                      (skip auto init)
#   bash install.sh --prefix /opt/mycelium/bin     (custom install dir)
#   bash install.sh --service                      (also install systemd unit)
#
# Behavior:
#   1. If a pre-built binary is at /tmp/mycelium-node-${OS}-${ARCH} or
#      $MYCELIUM_BIN, copy it to the install prefix.
#   2. Otherwise, if Go is on PATH and the source repo is reachable
#      (autodetected via $MYCELIUM_SRC or the script's own location),
#      build from source.
#   3. Optionally install a systemd unit (Linux only) and run
#      'mycelium-node init' to write the default node-config.yaml.
#
# This script is intentionally portable: bash 4+, no GNU-only flags.
# Tested on Ubuntu 22.04, Debian 12, macOS 14 (Apple Silicon + Intel).

set -euo pipefail

PROG_NAME="mycelium-node"

# AI mesh artifacts to bundle when --with-ai is passed. Paths are
# relative to the repo root that contains this script.
AI_PYTHON_FILES=(
  "node/python/lib/expert_server.py"
  "node/python/lib/expert_server_fast.py"
  "node/python/lib/gemma4_expert_loader.py"
  "node/python/lib/gemma4_coordinator.py"
  "node/python/lib/mesh_config.py"
  "node/python/bin/expert_worker.py"
  "node/python/bin/coordinator_serve.py"
  "node/python/bin/mycelium-ai"
  "scripts/mycelium-mesh-setup.sh"
  "scripts/systemd/mycelium-mesh-coordinator.service"
  "scripts/systemd/mycelium-mesh-worker@.service"
)
AI_PIP_DEPS=(
  "torch"
  "transformers>=5.6.0"
  "safetensors"
  "fastapi"
  "uvicorn[standard]"
  "pyyaml"
  "requests"
  "zeroconf"
)

OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
case "$OS" in
  linux)  PLATFORM="linux" ;;
  darwin) PLATFORM="darwin" ;;
  *) echo "install: unsupported OS '$OS' (Linux or macOS only); for Windows use install.ps1" >&2; exit 1 ;;
esac

ARCH_RAW="$(uname -m)"
case "$ARCH_RAW" in
  x86_64|amd64) ARCH="amd64" ;;
  arm64|aarch64) ARCH="arm64" ;;
  *) echo "install: unsupported arch '$ARCH_RAW'" >&2; exit 1 ;;
esac

# Defaults.
PREFIX_DEFAULT_USER="$HOME/.local/bin"
PREFIX_DEFAULT_ROOT="/usr/local/bin"
INSTALL_DIR=""
DO_INIT=1
DO_SERVICE=0
INVITE_FROM=""
FROM_URL=""
WITH_AI=0
AI_VENV_DIR=""
DO_AI_SETUP=0

while [[ $# -gt 0 ]]; do
  case "$1" in
    --prefix)       INSTALL_DIR="$2"; shift 2 ;;
    --no-init)      DO_INIT=0; shift ;;
    --service)      DO_SERVICE=1; shift ;;
    --invite-from)  INVITE_FROM="$2"; shift 2 ;;
    --from-url)     FROM_URL="$2"; shift 2 ;;
    --with-ai)      WITH_AI=1; shift ;;
    --ai-venv)      AI_VENV_DIR="$2"; shift 2 ;;
    --setup-ai)     DO_AI_SETUP=1; WITH_AI=1; shift ;;
    -h|--help)
      sed -n '2,32p' "$0"; exit 0 ;;
    *)
      echo "install: unknown flag '$1'" >&2; exit 2 ;;
  esac
done

if [[ -z "$INSTALL_DIR" ]]; then
  if [[ "$EUID" -eq 0 ]]; then
    INSTALL_DIR="$PREFIX_DEFAULT_ROOT"
  else
    INSTALL_DIR="$PREFIX_DEFAULT_USER"
  fi
fi

# Locate the binary or source.
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
GO_SRC="${MYCELIUM_SRC:-$REPO_ROOT/node/go-server}"
PREBUILT="${MYCELIUM_BIN:-/tmp/${PROG_NAME}-${PLATFORM}-${ARCH}}"

mkdir -p "$INSTALL_DIR"
TARGET="$INSTALL_DIR/$PROG_NAME"

build_from_source() {
  if ! command -v go >/dev/null 2>&1; then
    echo "install: no pre-built binary at $PREBUILT and 'go' is not on PATH; install Go 1.24+ or set MYCELIUM_BIN" >&2
    exit 1
  fi
  if [[ ! -d "$GO_SRC" ]]; then
    echo "install: Go source tree not found at $GO_SRC; set MYCELIUM_SRC" >&2
    exit 1
  fi
  echo "install: building from source ($GO_SRC) ..."
  ( cd "$GO_SRC" && go build -ldflags "-s -w -X main.version=$(date -u +%Y%m%d-%H%M%S)" -o "$TARGET" ./cmd/mesh-node )
}

# Resolution order: --from-url (download), $MYCELIUM_BIN / /tmp/<bin> (copy), source build.
if [[ -n "$FROM_URL" ]]; then
  DL_URL="${FROM_URL%/}/downloads/${PROG_NAME}-${PLATFORM}-${ARCH}"
  echo "install: downloading from $DL_URL"
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL --retry 3 -o "$TARGET" "$DL_URL"
  elif command -v wget >/dev/null 2>&1; then
    wget -q --tries=3 -O "$TARGET" "$DL_URL"
  else
    echo "install: need curl or wget to fetch from --from-url" >&2; exit 1
  fi
  chmod +x "$TARGET"
elif [[ -f "$PREBUILT" ]]; then
  echo "install: copying pre-built binary $PREBUILT -> $TARGET"
  cp "$PREBUILT" "$TARGET"
  chmod +x "$TARGET"
else
  build_from_source
fi

echo "install: $PROG_NAME installed to $TARGET"

# Verify it runs.
if ! "$TARGET" version >/dev/null 2>&1; then
  echo "install: warning: $TARGET version probe failed; binary may be broken" >&2
else
  echo "install: $("$TARGET" version)"
fi

# PATH hint for unprivileged installs.
if [[ ":$PATH:" != *":$INSTALL_DIR:"* ]]; then
  echo ""
  echo "Note: $INSTALL_DIR is not on your PATH. Add this to your shell rc:"
  echo "  export PATH=\"$INSTALL_DIR:\$PATH\""
fi

if (( DO_INIT )); then
  echo ""
  echo "Running 'mycelium-node init' ..."
  "$TARGET" init --force || {
    echo "install: init failed; you can re-run manually: $TARGET init --force"
    exit 1
  }
fi

# Auto-pair with the inviter if --invite-from is set. Best-effort: starts
# the node briefly to add the peer, then leaves it running so the user
# can hit it.
if [[ -n "$INVITE_FROM" ]]; then
  echo ""
  echo "install: auto-pairing with $INVITE_FROM ..."
  "$TARGET" start >/tmp/mycelium-bootstrap.log 2>&1 &
  NODE_PID=$!
  for i in {1..30}; do
    if curl -fsS http://127.0.0.1:8092/health >/dev/null 2>&1; then
      curl -fsS -X POST http://127.0.0.1:8092/mesh/peers \
        -H 'Content-Type: application/json' \
        -d "{\"address\":\"$INVITE_FROM\"}" >/dev/null 2>&1 \
        && echo "install: peer added: $INVITE_FROM"
      break
    fi
    sleep 1
  done
  if (( ! DO_SERVICE )); then
    # User isn't installing the systemd unit; leave the node running so
    # they immediately have a live mesh participant.
    disown $NODE_PID 2>/dev/null || true
    echo "install: mycelium-node started in background (PID $NODE_PID)"
  else
    kill $NODE_PID 2>/dev/null || true
    echo "install: bootstrap-pair complete; service will manage the daemon"
  fi
fi

if (( DO_SERVICE )); then
  case "$PLATFORM" in
    linux)
      if [[ "$EUID" -ne 0 ]]; then
        echo "install: --service on Linux requires root; re-run with sudo to install systemd unit"
      else
        UNIT="/etc/systemd/system/mycelium-node.service"
        cat > "$UNIT" <<UNITEOF
[Unit]
Description=Mycelium Node
After=network.target

[Service]
Type=simple
ExecStart=$TARGET start
Restart=on-failure
RestartSec=10
User=${SUDO_USER:-root}
StandardOutput=journal
StandardError=journal
SyslogIdentifier=mycelium-node

[Install]
WantedBy=multi-user.target
UNITEOF
        systemctl daemon-reload
        systemctl enable mycelium-node.service
        echo "install: systemd unit installed at $UNIT (run 'sudo systemctl start mycelium-node' to launch)"
      fi
      ;;
    darwin)
      # Per-user launchd agent so the daemon starts at login. Avoids
      # needing root and matches the "user-installable" model on macOS.
      PLIST_DIR="$HOME/Library/LaunchAgents"
      PLIST="$PLIST_DIR/com.thornveil.mycelium.plist"
      mkdir -p "$PLIST_DIR"
      cat > "$PLIST" <<PLISTEOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN"
  "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>          <string>com.thornveil.mycelium</string>
  <key>ProgramArguments</key>
  <array>
    <string>$TARGET</string>
    <string>start</string>
  </array>
  <key>RunAtLoad</key>      <true/>
  <key>KeepAlive</key>      <true/>
  <key>StandardOutPath</key><string>$HOME/Library/Logs/mycelium-node.log</string>
  <key>StandardErrorPath</key><string>$HOME/Library/Logs/mycelium-node.err.log</string>
</dict>
</plist>
PLISTEOF
      # Reload if already loaded (ignore errors).
      launchctl unload "$PLIST" 2>/dev/null || true
      launchctl load "$PLIST"
      echo "install: launchd agent installed at $PLIST (auto-starts at login)"
      echo "install: logs at $HOME/Library/Logs/mycelium-node{,.err}.log"
      ;;
    *)
      echo "install: --service not supported on $PLATFORM"
      ;;
  esac
fi


# ---------------------------------------------------------------------
# AI mesh bundling (--with-ai). Installs Python files + optional venv +
# systemd units + mycelium-mesh-setup helper.
# ---------------------------------------------------------------------
if (( WITH_AI )); then
  echo ""
  echo "==== AI mesh bundling ===="
  AI_PREFIX="${INSTALL_DIR%/bin}/mycelium-ai"
  if [[ "$INSTALL_DIR" == "/usr/local/bin" || "$INSTALL_DIR" == "$HOME/.local/bin" ]]; then
    AI_PREFIX="${INSTALL_DIR}/../share/mycelium-ai"
  fi
  AI_PREFIX="$(cd -- "$(dirname -- "$AI_PREFIX")" 2>/dev/null && pwd)/$(basename -- "$AI_PREFIX")" \
    || AI_PREFIX="$INSTALL_DIR/../share/mycelium-ai"

  mkdir -p "$AI_PREFIX/lib" "$AI_PREFIX/bin" "$AI_PREFIX/scripts/systemd"
  echo "install: bundling AI mesh files to $AI_PREFIX"

  for rel in "${AI_PYTHON_FILES[@]}"; do
    src="$REPO_ROOT/$rel"
    if [[ ! -f "$src" ]]; then
      echo "install: WARN: missing $rel (skipped)"; continue
    fi
    base="$(basename "$rel")"
    case "$rel" in
      node/python/lib/*)        dest="$AI_PREFIX/lib/$base" ;;
      node/python/bin/*)        dest="$AI_PREFIX/bin/$base" ;;
      scripts/systemd/*)        dest="$AI_PREFIX/scripts/systemd/$base" ;;
      scripts/*)                dest="$AI_PREFIX/scripts/$base" ;;
      *)                        dest="$AI_PREFIX/$base" ;;
    esac
    cp "$src" "$dest"
    chmod +x "$dest" 2>/dev/null || true
  done

  # Symlink mycelium-ai onto PATH so operators can call it (and the tray
  # can resolveAIBinary() it).
  ln -sf "$AI_PREFIX/bin/mycelium-ai" "$INSTALL_DIR/mycelium-ai"
  echo "install: mycelium-ai linked at $INSTALL_DIR/mycelium-ai"

  # Optional venv with the heavy deps. Skipped by default because torch
  # is multi-GB; operator can opt in with --ai-venv DIR.
  if [[ -n "$AI_VENV_DIR" ]]; then
    if ! command -v python3 >/dev/null 2>&1; then
      echo "install: WARN: python3 not on PATH; skipping AI venv"
    else
      echo "install: creating Python venv at $AI_VENV_DIR (this can take 5-10 min)"
      python3 -m venv "$AI_VENV_DIR"
      "$AI_VENV_DIR/bin/pip" install --quiet --upgrade pip
      "$AI_VENV_DIR/bin/pip" install --quiet "${AI_PIP_DEPS[@]}"
      echo "install: venv ready: $AI_VENV_DIR"
      echo "install: tip: export PYTHON_BIN=$AI_VENV_DIR/bin/python3"
    fi
  fi

  # systemd units (only when running as root on Linux).
  if [[ $EUID -eq 0 && "$PLATFORM" == "linux" ]]; then
    cp "$AI_PREFIX/scripts/systemd/mycelium-mesh-coordinator.service" \
       /etc/systemd/system/
    cp "$AI_PREFIX/scripts/systemd/mycelium-mesh-worker@.service" \
       /etc/systemd/system/
    systemctl daemon-reload
    echo "install: systemd units installed"
    echo "install:   sudo systemctl enable mycelium-mesh-coordinator"
  fi

  if (( DO_AI_SETUP )); then
    echo "install: running mesh-setup helper"
    bash "$AI_PREFIX/scripts/mycelium-mesh-setup.sh" || true
  else
    echo ""
    echo "To configure the AI mesh now (interactive):"
    echo "  bash $AI_PREFIX/scripts/mycelium-mesh-setup.sh"
    echo "Or, after configure:"
    echo "  mycelium-ai start    # bring up workers + coordinator"
    echo "  open http://localhost:8094/    # operator chat UI"
  fi
fi

echo ""
echo "Done. Next steps:"
echo "  $PROG_NAME status    # show config + recommendation"
echo "  $PROG_NAME start     # run the node in the foreground"
