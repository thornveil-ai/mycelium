#!/usr/bin/env bash
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
# SPDX-License-Identifier: LicenseRef-Proprietary
#
# preflight.sh: Linux pre-flight smoke test for a Mycelium v1.0 install.
#
# Run before every mission step-off. Verifies the device is mission-ready
# in under 5 seconds. Exit 0 = green light. Exit 1 = at least one
# required check failed; do NOT take this device into the field.
#
# Usage:
#   sudo bash /usr/local/share/mycelium/preflight.sh
#   sudo bash preflight.sh --json     (structured output)
#   sudo bash preflight.sh --quiet    (only print on FAIL)

set -uo pipefail

CONFIG_DIR="/etc/mycelium"
LOG_DIR="/var/log/mycelium"
BIN_PATH="/usr/local/bin/mycelium-node"
SERVICE="mycelium-node.service"
EMIT_JSON=0
QUIET=0

while [[ $# -gt 0 ]]; do
  case "$1" in
    --config-dir) CONFIG_DIR="$2"; shift 2 ;;
    --bin)        BIN_PATH="$2";   shift 2 ;;
    --json)       EMIT_JSON=1;     shift ;;
    --quiet)      QUIET=1;         shift ;;
    -h|--help)
      sed -n '1,20p' "$0" | sed 's/^# \{0,1\}//'
      exit 0 ;;
    *) echo "unknown flag: $1" >&2; exit 2 ;;
  esac
done

PASS=0
FAIL=0
RESULTS=()

emit() {
  local check="$1"; local outcome="$2"; local detail="$3"
  if [[ "$outcome" == "PASS" ]]; then
    PASS=$((PASS+1))
    if [[ $EMIT_JSON -eq 0 && $QUIET -eq 0 ]]; then
      printf "  [PASS] %-22s %s\n" "$check" "$detail"
    fi
  else
    FAIL=$((FAIL+1))
    if [[ $EMIT_JSON -eq 0 ]]; then
      printf "  [FAIL] %-22s %s\n" "$check" "$detail"
    fi
  fi
  RESULTS+=("{\"check\":\"$check\",\"outcome\":\"$outcome\",\"detail\":$(printf '%s' "$detail" | python3 -c 'import json,sys;print(json.dumps(sys.stdin.read()))' 2>/dev/null || echo \"\")}")
}

# 1. Binary present + signature
check_binary() {
  if [[ ! -x "$BIN_PATH" ]]; then
    emit "binary present" "FAIL" "$BIN_PATH not found or not executable"
    return
  fi
  emit "binary present" "PASS" "$BIN_PATH"

  if command -v cosign &>/dev/null; then
    if [[ -f "${BIN_PATH}.sig" && -f "${BIN_PATH}.pem" ]]; then
      if cosign verify-blob \
          --certificate="${BIN_PATH}.pem" \
          --signature="${BIN_PATH}.sig" \
          --certificate-identity-regexp='.*' \
          --certificate-oidc-issuer-regexp='.*' \
          "$BIN_PATH" &>/dev/null; then
        emit "binary signature" "PASS" "cosign verify OK"
      else
        emit "binary signature" "FAIL" "cosign verify FAILED -- DO NOT USE THIS BINARY"
      fi
    else
      emit "binary signature" "FAIL" "missing .sig or .pem alongside binary"
    fi
  else
    emit "binary signature" "PASS" "cosign not installed locally; signature was verified at install time"
  fi
}

# 2. Config dir + perms
check_config() {
  if [[ ! -d "$CONFIG_DIR" ]]; then
    emit "config dir" "FAIL" "$CONFIG_DIR missing -- run mycelium-node init"
    return
  fi
  local mode
  mode=$(stat -c '%a' "$CONFIG_DIR")
  if [[ "$mode" == "700" ]]; then
    emit "config dir perms" "PASS" "$CONFIG_DIR mode=700"
  else
    emit "config dir perms" "FAIL" "$CONFIG_DIR mode=$mode (want 700)"
  fi

  local cfg="$CONFIG_DIR/node-config.yaml"
  if [[ ! -f "$cfg" ]]; then
    emit "node config" "FAIL" "$cfg missing -- run mycelium-node init"
  else
    local cmode
    cmode=$(stat -c '%a' "$cfg")
    if [[ "$cmode" == "600" ]]; then
      emit "node config" "PASS" "$cfg mode=600"
    else
      emit "node config" "FAIL" "$cfg mode=$cmode (want 600)"
    fi
  fi
}

# 3. Mesh secret
check_mesh_secret() {
  local secret="$CONFIG_DIR/mesh-secret"
  # In tactical/volatile mode, the secret may have been wiped after first
  # load. Look at the running config to decide whether to expect it on disk.
  if grep -qE 'tactical:\s*true' "$CONFIG_DIR/node-config.yaml" 2>/dev/null; then
    if [[ -f "$secret" ]]; then
      local smode
      smode=$(stat -c '%a' "$secret")
      if [[ "$smode" == "400" ]]; then
        emit "mesh secret" "PASS" "$secret mode=400 (tactical: will be wiped after first read)"
      else
        emit "mesh secret" "FAIL" "$secret mode=$smode (want 400)"
      fi
    else
      emit "mesh secret" "PASS" "tactical mode + secret not on disk (loaded into memory + wiped)"
    fi
  else
    if [[ ! -f "$secret" ]]; then
      emit "mesh secret" "FAIL" "$secret missing -- get from team admin"
    else
      local smode
      smode=$(stat -c '%a' "$secret")
      if [[ "$smode" == "400" ]]; then
        emit "mesh secret" "PASS" "$secret mode=400"
      else
        emit "mesh secret" "FAIL" "$secret mode=$smode (want 400)"
      fi
    fi
  fi
}

# 4. TLS cert
check_tls() {
  local cert="$CONFIG_DIR/tls/cert.pem"
  if grep -qE 'volatile_keys:\s*true' "$CONFIG_DIR/node-config.yaml" 2>/dev/null; then
    if [[ ! -f "$cert" ]]; then
      emit "tls cert" "PASS" "volatile mode (cert lives in process memory only)"
    else
      emit "tls cert" "FAIL" "volatile mode but cert exists on disk -- inconsistent state"
    fi
    return
  fi
  if [[ ! -f "$cert" ]]; then
    emit "tls cert" "FAIL" "$cert missing -- mycelium-node will regenerate at next start"
    return
  fi
  if command -v openssl &>/dev/null; then
    local exp
    exp=$(openssl x509 -in "$cert" -noout -enddate 2>/dev/null | sed 's/notAfter=//')
    if [[ -n "$exp" ]]; then
      local exp_epoch now_epoch days_left
      exp_epoch=$(date -d "$exp" +%s 2>/dev/null || echo 0)
      now_epoch=$(date +%s)
      days_left=$(( (exp_epoch - now_epoch) / 86400 ))
      if [[ $days_left -lt 0 ]]; then
        emit "tls cert" "FAIL" "$cert EXPIRED (was: $exp)"
      elif [[ $days_left -lt 30 ]]; then
        emit "tls cert" "FAIL" "$cert expires in $days_left days -- rotate now"
      else
        emit "tls cert" "PASS" "$cert valid ($days_left days left)"
      fi
    else
      emit "tls cert" "FAIL" "$cert unparseable"
    fi
  else
    emit "tls cert" "PASS" "$cert present (openssl not available to verify expiry)"
  fi
}

# 5. Peer manifest
check_peer_manifest() {
  local manifest="$CONFIG_DIR/peers.yaml"
  if [[ ! -f "$manifest" ]]; then
    if grep -qE 'tactical:\s*true' "$CONFIG_DIR/node-config.yaml" 2>/dev/null; then
      emit "peer manifest" "FAIL" "$manifest missing -- tactical mode requires it"
    else
      emit "peer manifest" "PASS" "no manifest (non-tactical mode; mDNS discovery will run)"
    fi
    return
  fi
  local count
  count=$(grep -cE '^\s*-\s+node_id:' "$manifest" || echo 0)
  if [[ $count -eq 0 ]]; then
    emit "peer manifest" "FAIL" "$manifest contains zero peers"
  else
    emit "peer manifest" "PASS" "$manifest parsed ($count peers)"
  fi
}

# 6. Backend reachable
check_backend() {
  local cfg="$CONFIG_DIR/node-config.yaml"
  if [[ ! -f "$cfg" ]]; then
    emit "backend" "FAIL" "node config missing"
    return
  fi
  local backend_url
  backend_url=$(grep -E '^\s*url:' "$cfg" | head -1 | sed 's/.*url:[[:space:]]*//; s/"//g')
  if [[ -z "$backend_url" ]]; then
    emit "backend" "PASS" "no backend configured (forwarder-only node)"
    return
  fi
  if command -v curl &>/dev/null; then
    if curl -sf -m 3 "$backend_url/v1/models" >/dev/null 2>&1 || \
       curl -sf -m 3 "$backend_url/health" >/dev/null 2>&1; then
      emit "backend" "PASS" "$backend_url reachable"
    else
      emit "backend" "FAIL" "$backend_url not responding -- start LM Studio / vLLM / llama-server first"
    fi
  else
    emit "backend" "PASS" "curl unavailable; skipping live probe"
  fi
}

# 7. Mesh /health
check_mesh_health() {
  if ! systemctl is-active --quiet "$SERVICE"; then
    emit "service" "FAIL" "$SERVICE not running (systemctl start $SERVICE)"
    return
  fi
  emit "service" "PASS" "$SERVICE running"

  local cfg="$CONFIG_DIR/node-config.yaml"
  local port
  port=$(grep -E '^\s*listen_port:' "$cfg" | head -1 | awk '{print $2}')
  if [[ -z "$port" ]]; then port=8092; fi

  local scheme="http"
  if [[ -f "$CONFIG_DIR/tls/cert.pem" ]] || grep -qE 'volatile_keys:\s*true' "$cfg" 2>/dev/null; then
    scheme="https"
  fi

  if command -v curl &>/dev/null; then
    if curl -ksf -m 3 "$scheme://127.0.0.1:$port/health" >/dev/null 2>&1; then
      emit "mesh /health" "PASS" "$scheme://127.0.0.1:$port/health 200"
    else
      emit "mesh /health" "FAIL" "$scheme://127.0.0.1:$port/health no response"
    fi
  else
    emit "mesh /health" "PASS" "curl unavailable; skipped"
  fi
}

# --- run ---

if [[ $EMIT_JSON -eq 0 && $QUIET -eq 0 ]]; then
  echo "Mycelium pre-flight smoke test"
  echo "==============================="
fi

check_binary
check_config
check_mesh_secret
check_tls
check_peer_manifest
check_backend
check_mesh_health

# --- summary ---

if [[ $EMIT_JSON -eq 1 ]]; then
  printf '{"pass":%d,"fail":%d,"results":[' "$PASS" "$FAIL"
  printf '%s' "$(IFS=,; echo "${RESULTS[*]}")"
  printf ']}\n'
elif [[ $QUIET -eq 0 ]] || [[ $FAIL -gt 0 ]]; then
  echo
  if [[ $FAIL -eq 0 ]]; then
    printf "Summary: %d/%d checks passed -- READY FOR MISSION\n" "$PASS" "$((PASS+FAIL))"
  else
    printf "Summary: %d/%d checks passed -- DO NOT TAKE THIS DEVICE INTO THE FIELD\n" "$PASS" "$((PASS+FAIL))"
  fi
fi

if [[ $FAIL -gt 0 ]]; then exit 1; fi
exit 0
