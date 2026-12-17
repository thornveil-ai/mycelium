#!/usr/bin/env bash
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
# SPDX-License-Identifier: LicenseRef-Proprietary
#
# uninstall.sh: remove mycelium-node binary, systemd unit, and config.
# By default, KEEPS the node-config.yaml (use --purge to delete it).

set -euo pipefail

PROG_NAME="mycelium-node"
PURGE=0
PREFIX=""

while [[ $# -gt 0 ]]; do
  case "$1" in
    --purge)  PURGE=1; shift ;;
    --prefix) PREFIX="$2"; shift 2 ;;
    -h|--help)
      sed -n '2,12p' "$0"; exit 0 ;;
    *)
      echo "uninstall: unknown flag '$1'" >&2; exit 2 ;;
  esac
done

candidates=(
  "$HOME/.local/bin/$PROG_NAME"
  "/usr/local/bin/$PROG_NAME"
)
if [[ -n "$PREFIX" ]]; then
  candidates=("$PREFIX/$PROG_NAME")
fi

removed=0
for c in "${candidates[@]}"; do
  if [[ -f "$c" ]]; then
    rm -f "$c"
    echo "uninstall: removed $c"
    removed=1
  fi
done
if (( ! removed )); then
  echo "uninstall: no $PROG_NAME binary found at known locations"
fi

# systemd unit (Linux only).
UNIT="/etc/systemd/system/mycelium-node.service"
if [[ -f "$UNIT" ]]; then
  if [[ "$EUID" -ne 0 ]]; then
    echo "uninstall: $UNIT exists but you are not root; skipping (re-run with sudo to remove)"
  else
    systemctl stop mycelium-node.service 2>/dev/null || true
    systemctl disable mycelium-node.service 2>/dev/null || true
    rm -f "$UNIT"
    systemctl daemon-reload
    echo "uninstall: removed $UNIT"
  fi
fi

if (( PURGE )); then
  for cfg in "$HOME/.mycelium/node-config.yaml" "${XDG_CONFIG_HOME:-}/mycelium/node-config.yaml"; do
    if [[ -n "$cfg" && -f "$cfg" ]]; then
      rm -f "$cfg"
      echo "uninstall: removed $cfg"
    fi
  done
else
  echo "uninstall: kept node-config.yaml (use --purge to delete)"
fi

echo "Done."
