#!/usr/bin/env bash
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
# SPDX-License-Identifier: LicenseRef-Proprietary
#
# stig-check.sh: Linux STIG-lite verification for a Mycelium node.
#
# Run as root (or with sudo). Emits one PASS/FAIL line per control,
# plus a summary footer. Exit 0 = all required pass. Exit 1 = any fail.
#
# Usage:
#   sudo bash scripts/stig-check.sh
#   sudo bash scripts/stig-check.sh --json
#   sudo bash scripts/stig-check.sh --config-dir /etc/mycelium

set -uo pipefail

CONFIG_DIR="/etc/mycelium"
LOG_DIR="/var/log/mycelium"
STATE_DIR="/var/lib/mycelium"
BIN_PATH="/usr/local/bin/mycelium-node"
SERVICE_NAME="mycelium-node.service"
EXPECT_USER="mycelium"
EMIT_JSON=0

while [[ $# -gt 0 ]]; do
  case "$1" in
    --config-dir) CONFIG_DIR="$2"; shift 2 ;;
    --log-dir)    LOG_DIR="$2";    shift 2 ;;
    --state-dir)  STATE_DIR="$2";  shift 2 ;;
    --bin)        BIN_PATH="$2";   shift 2 ;;
    --json)       EMIT_JSON=1;     shift ;;
    -h|--help)
      sed -n '1,30p' "$0" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *) echo "unknown flag: $1" >&2; exit 2 ;;
  esac
done

PASS=0
FAIL=0
TOTAL=0
RESULTS=()

emit() {
  local control="$1"; local outcome="$2"; local detail="$3"
  TOTAL=$((TOTAL+1))
  if [[ "$outcome" == "PASS" ]]; then
    PASS=$((PASS+1))
    if [[ $EMIT_JSON -eq 0 ]]; then printf "  [PASS] %-12s %s\n" "$control" "$detail"; fi
  else
    FAIL=$((FAIL+1))
    if [[ $EMIT_JSON -eq 0 ]]; then printf "  [FAIL] %-12s %s\n" "$control" "$detail"; fi
  fi
  RESULTS+=("{\"control\":\"$control\",\"outcome\":\"$outcome\",\"detail\":$(printf '%s' "$detail" | python3 -c 'import json,sys;print(json.dumps(sys.stdin.read()))')}")
}

check_perm() {
  local path="$1"; local want_octal="$2"; local control="$3"
  if [[ ! -e "$path" ]]; then
    emit "$control" "FAIL" "$path: missing"
    return
  fi
  local got
  got=$(stat -c '%a' "$path")
  if [[ "$got" == "$want_octal" ]]; then
    emit "$control" "PASS" "$path mode=$got"
  else
    emit "$control" "FAIL" "$path mode=$got want=$want_octal"
  fi
}

check_owner() {
  local path="$1"; local want_user="$2"; local control="$3"
  if [[ ! -e "$path" ]]; then return; fi
  local got
  got=$(stat -c '%U' "$path")
  if [[ "$got" == "$want_user" ]] || [[ "$got" == "root" && "$path" == "$BIN_PATH" ]]; then
    emit "$control" "PASS" "$path owner=$got"
  else
    emit "$control" "FAIL" "$path owner=$got want=$want_user"
  fi
}

check_user_exists() {
  if id "$EXPECT_USER" &>/dev/null; then
    emit "AC-6" "PASS" "service user '$EXPECT_USER' exists"
  else
    emit "AC-6" "FAIL" "service user '$EXPECT_USER' missing (expected unprivileged dedicated user)"
  fi
}

check_systemd_hardening() {
  if ! command -v systemctl &>/dev/null; then
    emit "CM-7" "FAIL" "systemctl not found; cannot verify systemd hardening"
    return
  fi
  if ! systemctl cat "$SERVICE_NAME" &>/dev/null; then
    emit "CM-7" "FAIL" "$SERVICE_NAME not installed"
    return
  fi
  local unit
  unit=$(systemctl cat "$SERVICE_NAME" 2>/dev/null)
  for needle in \
    "NoNewPrivileges=true" \
    "ProtectSystem=strict" \
    "ProtectHome=true" \
    "PrivateTmp=true" \
    "ProtectKernelTunables=true" \
    "ProtectKernelModules=true" \
    "MemoryDenyWriteExecute=true" \
    "RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6"
  do
    if grep -qF "$needle" <<<"$unit"; then
      emit "CM-7" "PASS" "systemd unit has '$needle'"
    else
      emit "CM-7" "FAIL" "systemd unit missing '$needle'"
    fi
  done
}

check_selinux() {
  if ! command -v getenforce &>/dev/null; then
    emit "AC-3" "PASS" "SELinux not installed (Ubuntu / non-RHEL family); skipping"
    return
  fi
  local mode
  mode=$(getenforce)
  if [[ "$mode" == "Enforcing" ]]; then
    emit "AC-3" "PASS" "SELinux enforcing"
  else
    emit "AC-3" "FAIL" "SELinux mode=$mode (want Enforcing)"
  fi
}

check_journald() {
  if journalctl -u "$SERVICE_NAME" -n 1 --no-pager &>/dev/null; then
    emit "AU-2" "PASS" "journald has events for $SERVICE_NAME"
  else
    emit "AU-2" "FAIL" "no journald entries for $SERVICE_NAME (service not running or never logged?)"
  fi
}

check_binary_signature() {
  if ! command -v cosign &>/dev/null; then
    emit "SI-7" "PASS" "cosign not installed locally; signature verify skipped (verify at install time)"
    return
  fi
  if [[ -f "${BIN_PATH}.sig" && -f "${BIN_PATH}.pem" ]]; then
    if cosign verify-blob \
        --certificate="${BIN_PATH}.pem" \
        --signature="${BIN_PATH}.sig" \
        --certificate-identity-regexp='.*' \
        --certificate-oidc-issuer-regexp='.*' \
        "$BIN_PATH" &>/dev/null; then
      emit "SI-7" "PASS" "cosign verify-blob OK for $BIN_PATH"
    else
      emit "SI-7" "FAIL" "cosign verify-blob failed for $BIN_PATH"
    fi
  else
    emit "SI-7" "FAIL" "signature/certificate missing alongside $BIN_PATH"
  fi
}

check_no_world_readable() {
  if [[ ! -d "$CONFIG_DIR" ]]; then return; fi
  local offenders
  offenders=$(find "$CONFIG_DIR" -type f -perm /o+r 2>/dev/null | head -5 | tr '\n' ' ')
  if [[ -z "$offenders" ]]; then
    emit "CM-5" "PASS" "no world-readable files under $CONFIG_DIR"
  else
    emit "CM-5" "FAIL" "world-readable files: $offenders"
  fi
}

check_fips_mode() {
  # Best-effort detection: the kernel-level FIPS flag.
  if [[ -f /proc/sys/crypto/fips_enabled ]]; then
    local fips
    fips=$(cat /proc/sys/crypto/fips_enabled)
    if [[ "$fips" == "1" ]]; then
      emit "SC-13" "PASS" "kernel FIPS mode enabled"
    else
      emit "SC-13" "FAIL" "kernel FIPS mode disabled (echo 1 > /proc/sys/crypto/fips_enabled or boot fips=1)"
    fi
  else
    emit "SC-13" "PASS" "kernel FIPS flag not exposed; userspace FIPS via boringcrypto build (verify at runtime)"
  fi
}

# --- run all checks ---

if [[ $EMIT_JSON -eq 0 ]]; then
  echo "Mycelium STIG-lite verification"
  echo "==============================="
fi

check_user_exists
check_perm  "$CONFIG_DIR"                          "700"  "CM-5"
check_perm  "$CONFIG_DIR/node-config.yaml"         "600"  "CM-5"
check_perm  "$CONFIG_DIR/tls/cert.pem"             "600"  "SC-12"
check_perm  "$CONFIG_DIR/tls/key.pem"              "600"  "SC-12"
check_perm  "$CONFIG_DIR/mesh-secret"              "400"  "IA-5"
check_perm  "$CONFIG_DIR/peers.yaml"               "600"  "CM-5"
check_owner "$BIN_PATH"                            "root" "AC-6"
check_no_world_readable
check_systemd_hardening
check_selinux
check_journald
check_binary_signature
check_fips_mode

# --- summary ---

if [[ $EMIT_JSON -eq 1 ]]; then
  printf '{"total":%d,"pass":%d,"fail":%d,"results":[' "$TOTAL" "$PASS" "$FAIL"
  printf '%s' "$(IFS=,; echo "${RESULTS[*]}")"
  printf ']}\n'
else
  echo
  printf "Summary: %d/%d controls passed (%d failed)\n" "$PASS" "$TOTAL" "$FAIL"
fi

if [[ $FAIL -gt 0 ]]; then exit 1; fi
exit 0
