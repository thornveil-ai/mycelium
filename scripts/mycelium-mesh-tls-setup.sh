#!/usr/bin/env bash
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

# mycelium-mesh-tls-setup: generate mTLS certificates for the AI mesh.
#
# Creates:
#   ~/.mycelium/tls/ca.crt           Mesh root CA (shared across team)
#   ~/.mycelium/tls/ca.key            Private CA key (only on inviting device)
#   ~/.mycelium/tls/server.crt       Server cert (workers + coordinator-as-server)
#   ~/.mycelium/tls/server.key
#   ~/.mycelium/tls/client.crt       Client cert (coordinator-as-client to workers)
#   ~/.mycelium/tls/client.key
#
# Both server and client certs are signed by the mesh CA. mTLS = both
# sides present certs; both verify against the CA. This means:
#   - A rogue process can't connect to a worker without a valid client cert
#   - A spoofed worker can't fool the coordinator without a CA-signed cert
#   - The CA root is the trust anchor; ship its public key (ca.crt) to
#     teammates via the existing Mycelium invite-token flow
#
# Re-runnable: backs up existing certs to .bak.$timestamp before
# regenerating. Use --force to skip the backup confirmation.
#
# For real LAN deployment: run this once on the team-leader's device,
# then transfer ca.crt + signed client/server certs to each teammate's
# Toughbook via the existing QR/Bluetooth invite flow. Each Toughbook
# only needs the SAME ca.crt + ITS OWN signed cert pair.

set -u
set -o pipefail

FORCE=0
CN_PREFIX="mycelium-mesh"
DAYS_VALID=825   # Apple max for non-CA certs since Sep 2020; safe ceiling
TLS_DIR="${HOME}/.mycelium/tls"

while [[ $# -gt 0 ]]; do
    case "$1" in
        --force)        FORCE=1 ;;
        --cn-prefix)    CN_PREFIX="$2"; shift ;;
        --days)         DAYS_VALID="$2"; shift ;;
        --tls-dir)      TLS_DIR="$2"; shift ;;
        -h|--help)
            sed -n '1,30p' "$0"; exit 0 ;;
        *) echo "unknown arg: $1" >&2; exit 2 ;;
    esac
    shift
done

if ! command -v openssl >/dev/null 2>&1; then
    echo "ERROR: openssl not on PATH" >&2
    exit 3
fi

mkdir -p "$TLS_DIR"
chmod 700 "$TLS_DIR"

# Backup existing certs if present (and not --force).
if ls "$TLS_DIR"/*.crt "$TLS_DIR"/*.key >/dev/null 2>&1; then
    if [[ "$FORCE" != "1" ]]; then
        ts=$(date +%Y%m%d-%H%M%S)
        echo "[tls] existing certs found; backing up to $TLS_DIR/backup-$ts/"
        mkdir -p "$TLS_DIR/backup-$ts"
        cp "$TLS_DIR"/*.crt "$TLS_DIR"/*.key "$TLS_DIR/backup-$ts/" 2>/dev/null || true
    fi
fi

# ---------------------------------------------------------------------
# 1. Mesh root CA
# ---------------------------------------------------------------------
if [[ ! -f "$TLS_DIR/ca.key" || "$FORCE" == "1" ]]; then
    echo "[tls] generating mesh CA"
    openssl genrsa -out "$TLS_DIR/ca.key" 4096 2>/dev/null
    openssl req -x509 -new -nodes \
        -key "$TLS_DIR/ca.key" \
        -sha256 -days 3650 \
        -subj "/CN=${CN_PREFIX}-ca" \
        -out "$TLS_DIR/ca.crt"
    chmod 600 "$TLS_DIR/ca.key"
else
    echo "[tls] reusing existing CA at $TLS_DIR/ca.crt"
fi

# ---------------------------------------------------------------------
# 2. Server cert (used by workers + coordinator's API)
# ---------------------------------------------------------------------
echo "[tls] generating server cert"
openssl genrsa -out "$TLS_DIR/server.key" 2048 2>/dev/null
openssl req -new \
    -key "$TLS_DIR/server.key" \
    -subj "/CN=${CN_PREFIX}-server" \
    -out "$TLS_DIR/server.csr" 2>/dev/null

# v3 SAN extensions: loopback + this-device's-LAN-IPs so the cert
# is valid for typical Toughbook IPs (LAN + Tailscale + WiFi mesh)
# without re-signing per device. Auto-detects extra IPs.
EXTRA_IPS=""
ip_idx=3
# Auto-detect: every IPv4 on every non-loopback interface.
if command -v ip >/dev/null 2>&1; then
    while read -r ipv4; do
        [[ -z "$ipv4" || "$ipv4" == "127.0.0.1" ]] && continue
        EXTRA_IPS+="IP.${ip_idx} = $ipv4
"
        ip_idx=$((ip_idx + 1))
    done < <(ip -4 -o addr show scope global 2>/dev/null | awk '{print $4}' | cut -d/ -f1)
fi

cat > "$TLS_DIR/server.ext" <<EOF
authorityKeyIdentifier=keyid,issuer
basicConstraints=CA:FALSE
keyUsage = digitalSignature, keyEncipherment
extendedKeyUsage = serverAuth, clientAuth
subjectAltName = @alt_names
[alt_names]
DNS.1 = localhost
DNS.2 = ${CN_PREFIX}-server
DNS.3 = *.local
IP.1 = 127.0.0.1
IP.2 = ::1
EOF
# Append auto-detected LAN/Tailscale IPs after the heredoc closes.
# (Embedding them in the heredoc breaks the terminator detection when
# EXTRA_IPS expands to multi-line text.)
if [[ -n "$EXTRA_IPS" ]]; then
    printf "%s" "$EXTRA_IPS" >> "$TLS_DIR/server.ext"
fi

openssl x509 -req \
    -in "$TLS_DIR/server.csr" \
    -CA "$TLS_DIR/ca.crt" \
    -CAkey "$TLS_DIR/ca.key" \
    -CAcreateserial \
    -out "$TLS_DIR/server.crt" \
    -days "$DAYS_VALID" \
    -sha256 \
    -extfile "$TLS_DIR/server.ext" 2>/dev/null

rm -f "$TLS_DIR/server.csr" "$TLS_DIR/server.ext"
chmod 600 "$TLS_DIR/server.key"

# ---------------------------------------------------------------------
# 3. Client cert (used by the coordinator when calling worker endpoints)
# ---------------------------------------------------------------------
echo "[tls] generating client cert"
openssl genrsa -out "$TLS_DIR/client.key" 2048 2>/dev/null
openssl req -new \
    -key "$TLS_DIR/client.key" \
    -subj "/CN=${CN_PREFIX}-client" \
    -out "$TLS_DIR/client.csr" 2>/dev/null

cat > "$TLS_DIR/client.ext" <<EOF
authorityKeyIdentifier=keyid,issuer
basicConstraints=CA:FALSE
keyUsage = digitalSignature
extendedKeyUsage = clientAuth
EOF

openssl x509 -req \
    -in "$TLS_DIR/client.csr" \
    -CA "$TLS_DIR/ca.crt" \
    -CAkey "$TLS_DIR/ca.key" \
    -CAcreateserial \
    -out "$TLS_DIR/client.crt" \
    -days "$DAYS_VALID" \
    -sha256 \
    -extfile "$TLS_DIR/client.ext" 2>/dev/null

rm -f "$TLS_DIR/client.csr" "$TLS_DIR/client.ext"
chmod 600 "$TLS_DIR/client.key"

# ---------------------------------------------------------------------
# Done
# ---------------------------------------------------------------------
echo ""
echo "[tls] === done ==="
echo "[tls] files in $TLS_DIR:"
ls -la "$TLS_DIR"/ca.crt "$TLS_DIR"/server.{crt,key} "$TLS_DIR"/client.{crt,key} 2>/dev/null

echo ""
echo "[tls] Update ~/.mycelium/mesh.yaml to enable mTLS:"
cat <<EOF
tls:
  enabled: true
  ca_cert: $TLS_DIR/ca.crt
  server_cert: $TLS_DIR/server.crt
  server_key: $TLS_DIR/server.key
  client_cert: $TLS_DIR/client.crt
  client_key: $TLS_DIR/client.key
EOF

echo ""
echo "[tls] For team deployment: ship $TLS_DIR/ca.crt + a signed server.crt/server.key"
echo "[tls] to each teammate's Toughbook via the Mycelium invite-token flow."
echo "[tls] Do NOT share ca.key -- keep it on the inviting device only."
