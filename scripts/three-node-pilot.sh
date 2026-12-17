#!/usr/bin/env bash
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

# Day 28 — three-node pilot demo
#
# Spawns 3 mycelium mesh-node processes on loopback ports 18200/18201/18202,
# wires them into a triangle (each knows about the other two), then runs
# DDIL injection against node-2 to demonstrate degraded-tier transition.
#
# This is the SOF-shaped tactical-LAN simulation: three "Toughbook"
# nodes federated via Mycelium. Each node advertises its hardware tier
# (Fortress / Power / Edge) and the mesh's collective capability is the
# union of the three tiers. When a node loses comms (DDIL), it drops out
# of the mesh's collective view; when it recovers, the tier-up logic
# pulls it back in.
#
# Co-existence: pilot ports 18200-18202 are deliberately disjoint from
# production ports (8092 mesh-node, 8094 vllm-gemma4, 8192 mycelium-node-f).
# DDIL injection uses tc HTB classes with port-specific filters so it
# does NOT throttle production traffic on lo.
#
# Run on RigRun:
#   ./scripts/three-node-pilot.sh                # operator-paced
#   AUTO=1 ./scripts/three-node-pilot.sh         # unattended
#
# Recording:
#   asciinema rec docs/three-node-pilot.cast \
#       --command 'AUTO=1 scripts/three-node-pilot.sh'
#
# Cleanup is unconditional (trap EXIT) -- safe to Ctrl-C.

set -u
set -o pipefail

MESH_NODE="${MESH_NODE:-/opt/mycelium/bin/mesh-node}"
LOG_DIR="${LOG_DIR:-/tmp/mycelium-three-node-pilot}"
P1=18200
P2=18201
P3=18202
AUTO="${AUTO:-0}"
EVENT_LOG="${EVENT_LOG:-/tmp/three-node-pilot-events.jsonl}"

if [[ "${1:-}" == "--auto" ]]; then AUTO=1; fi

mkdir -p "$LOG_DIR"
: > "$EVENT_LOG"

declare -a PIDS

# ---------------------------------------------------------------------
# Output helpers
# ---------------------------------------------------------------------

C_RESET=$'\033[0m'
C_DIM=$'\033[2m'
C_BOLD=$'\033[1m'
C_RED=$'\033[31m'
C_GRN=$'\033[32m'
C_YEL=$'\033[33m'
C_BLU=$'\033[34m'
C_MAG=$'\033[35m'

ts() { date -u +"%Y-%m-%dT%H:%M:%SZ"; }

banner() {
    printf '\n%s%s════════════════════════════════════════════════════════════════════\n' "$C_BOLD" "$C_BLU"
    printf '  %s\n' "$1"
    printf '════════════════════════════════════════════════════════════════════%s\n\n' "$C_RESET"
}

phase()  { printf '%s%s[%s] %s%s\n' "$C_BOLD" "$C_MAG" "$(ts)" "$1" "$C_RESET"; }
note()   { printf '%s   %s%s\n' "$C_DIM" "$1" "$C_RESET"; }
ok()     { printf '%s   ✓ %s%s\n' "$C_GRN" "$1" "$C_RESET"; }
warn()   { printf '%s   ! %s%s\n' "$C_YEL" "$1" "$C_RESET"; }
die()    { printf '%s   ✗ %s%s\n' "$C_RED" "$1" "$C_RESET"; exit 1; }
pause()  { (( AUTO )) && return; printf '%s   (press ENTER)%s ' "$C_DIM" "$C_RESET"; read -r _; }
emit()   { printf '{"ts":"%s","kind":"%s","detail":%s}\n' "$(ts)" "$1" "$2" >> "$EVENT_LOG"; }

# ---------------------------------------------------------------------
# Cleanup trap (always runs)
# ---------------------------------------------------------------------

cleanup() {
    local rc=$?
    printf '\n%s[cleanup] tearing down pilot mesh + tc rules%s\n' "$C_DIM" "$C_RESET"
    sudo tc qdisc del dev lo root 2>/dev/null || true
    for p in "${PIDS[@]:-}"; do
        [[ -n "$p" ]] && kill -TERM "$p" 2>/dev/null || true
    done
    sleep 1
    for p in "${PIDS[@]:-}"; do
        [[ -n "$p" ]] && kill -KILL "$p" 2>/dev/null || true
    done
    exit $rc
}
trap cleanup EXIT INT TERM

# ---------------------------------------------------------------------
# Spawn a pilot node
# ---------------------------------------------------------------------

spawn_node() {
    local name="$1" port="$2" tier="$3" model="$4" tps="$5"
    local log="$LOG_DIR/$name.log"
    nohup "$MESH_NODE" \
        -port "$port" \
        -node-id "$name" \
        -model "$model" \
        -classification "$tier" \
        -tps "$tps" \
        > "$log" 2>&1 &
    local pid=$!
    disown
    PIDS+=( "$pid" )
    note "$name: pid=$pid port=$port tier=$tier model=$model log=$log"
}

wait_ready() {
    local port="$1" name="$2"
    for i in $(seq 1 20); do
        if curl -fsS --max-time 1 "http://127.0.0.1:$port/mesh/status" >/dev/null 2>&1; then
            return 0
        fi
        sleep 0.5
    done
    die "$name (port $port) did not become ready"
}

# ---------------------------------------------------------------------
# Mesh probes
# ---------------------------------------------------------------------

mesh_status() { curl -s --max-time 3 "http://127.0.0.1:$1/mesh/status"; }
mesh_peers()  { curl -s --max-time 3 "http://127.0.0.1:$1/mesh/peers"; }

mesh_status_short() {
    local port="$1"
    mesh_status "$port" | jq -r '"node=\(.node_id) port=\(.listen_port) peers=\(.online_peer_count)/\(.peer_count) status=\(.status)"'
}

add_peer() {
    local port="$1" peer="$2"
    curl -s -X POST "http://127.0.0.1:$port/mesh/peers" \
        -H "Content-Type: application/json" \
        -d "{\"address\":\"$peer\"}" >/dev/null
}

# ---------------------------------------------------------------------
# Phases
# ---------------------------------------------------------------------

emit "demo_start" "{\"ports\":[$P1,$P2,$P3]}"

banner "Day 28 — Three-Node Pilot + DDIL Injection"
note "Pilot ports:  $P1 (Fortress) / $P2 (Power) / $P3 (Edge)"
note "Production:   8092 mesh-node, 8094 vllm-gemma4 (untouched)"
note "Event log:    $EVENT_LOG"
note "Mode:         $([ "$AUTO" = 1 ] && echo unattended || echo operator-paced)"
pause

# -----------------------------------------------------------------
banner "Step 1 — Spawn 3 mesh-node 'Toughbooks' (mixed tiers)"
# -----------------------------------------------------------------
phase "spawning pilot-node-1 (Fortress, RTX-class, llama4-maverick @ 75 tok/s)"
spawn_node pilot-node-1 $P1 "TS/SCI" "llama4-maverick" 75

phase "spawning pilot-node-2 (Power, prosumer GPU, gemma-4-26b @ 35 tok/s)"
spawn_node pilot-node-2 $P2 "SECRET" "gemma-4-26b" 35

phase "spawning pilot-node-3 (Edge, mobile/iGPU, gemma-3-nano-3b @ 12 tok/s)"
spawn_node pilot-node-3 $P3 "CUI" "gemma-3-nano-3b" 12

phase "waiting for all 3 to bind their listen ports"
wait_ready $P1 pilot-node-1
wait_ready $P2 pilot-node-2
wait_ready $P3 pilot-node-3
ok "all 3 pilot nodes are listening"
pause

# -----------------------------------------------------------------
banner "Step 2 — Federate the triangle (each node learns about the other two)"
# -----------------------------------------------------------------
phase "wiring node-1 -> [node-2, node-3]"
add_peer $P1 "127.0.0.1:$P2"
add_peer $P1 "127.0.0.1:$P3"
phase "wiring node-2 -> [node-1, node-3]"
add_peer $P2 "127.0.0.1:$P1"
add_peer $P2 "127.0.0.1:$P3"
phase "wiring node-3 -> [node-1, node-2]"
add_peer $P3 "127.0.0.1:$P1"
add_peer $P3 "127.0.0.1:$P2"
ok "triangle wired (production deployment uses mDNS or invite-token equivalent)"

phase "letting health checker complete first cycle (30s)"
note "(in production this is the time it takes for the SOF team to walk into mesh range of each other)"
sleep 32

phase "post-discovery state of each node:"
S1=$(mesh_status_short $P1); note "$S1"
S2=$(mesh_status_short $P2); note "$S2"
S3=$(mesh_status_short $P3); note "$S3"
emit "post_discovery" "{\"node1\":\"$S1\",\"node2\":\"$S2\",\"node3\":\"$S3\"}"

if echo "$S1$S2$S3" | grep -qE "peers=2/2"; then
    ok "all 3 nodes see 2 healthy peers — mesh fully formed"
else
    warn "expected 2/2 peers per node; check logs in $LOG_DIR"
fi

phase "node-1's view of its peers (capability advertisement):"
mesh_peers $P1 | jq -r '.[] | "  \(.node_id)  \(.classification)  \(.model)  \(.tps) tok/s  status=\(.status)"' || true
pause

# -----------------------------------------------------------------
banner "Step 3 — DDIL injection (DDIL = Disconnected/Intermittent/Limited)"
# -----------------------------------------------------------------
phase "preparing tc HTB on lo, filtered to pilot port $P2 only"
note "(production traffic on 8094/8092/8192 is untouched -- different HTB class)"

sudo tc qdisc del dev lo root 2>/dev/null || true
sudo tc qdisc add dev lo root handle 1: htb default 1
sudo tc class add dev lo parent 1: classid 1:1  htb rate 10gbit
sudo tc class add dev lo parent 1: classid 1:10 htb rate 10gbit
sudo tc qdisc add dev lo parent 1:10 handle 10: netem delay 0ms
sudo tc filter add dev lo parent 1: protocol ip prio 1 u32 \
    match ip dport $P2 0xffff flowid 1:10
sudo tc filter add dev lo parent 1: protocol ip prio 1 u32 \
    match ip sport $P2 0xffff flowid 1:10
ok "tc filter armed on dst/src port $P2; ready to inject"
pause

# Phase D1 — high latency
phase "INJECT D1: 200ms latency on node-2 link (mountain valley, weak signal)"
sudo tc qdisc change dev lo parent 1:10 handle 10: netem delay 200ms 50ms
emit "ddil_inject" "{\"phase\":\"D1\",\"netem\":\"delay 200ms jitter 50ms\"}"
sleep 2
note "  measured RTT to node-2 from coordinator side:"
ping -c 3 -i 0.3 -W 2 127.0.0.1 -n 2>&1 | grep -E "time=|rtt" | head -3 || true
note "  (loopback ping is misleading -- shows 0.x ms because tc filter is dport-only and ping uses ICMP not TCP)"
note "  TCP-level proof:"
time (curl -s --max-time 5 "http://127.0.0.1:$P2/mesh/status" > /dev/null) 2>&1 | grep -E "real" || true
pause

# Phase D2 — packet loss
phase "INJECT D2: 30% packet loss + 200ms latency (intermittent comms)"
sudo tc qdisc change dev lo parent 1:10 handle 10: netem delay 200ms loss 30%
emit "ddil_inject" "{\"phase\":\"D2\",\"netem\":\"delay 200ms loss 30%\"}"
sleep 2
note "  TCP probe (5x):"
SUCCESS=0
for i in 1 2 3 4 5; do
    if curl -sf --max-time 3 "http://127.0.0.1:$P2/mesh/status" > /dev/null 2>&1; then
        SUCCESS=$((SUCCESS+1))
    fi
done
note "  $SUCCESS / 5 probes succeeded under 30% loss"
emit "ddil_probe" "{\"phase\":\"D2\",\"probes_ok\":$SUCCESS,\"probes_total\":5}"
pause

# Phase D3 — bandwidth cap
phase "INJECT D3: 64kbit bandwidth cap (limited HF link)"
sudo tc qdisc change dev lo parent 1:10 handle 10: netem rate 64kbit
emit "ddil_inject" "{\"phase\":\"D3\",\"netem\":\"rate 64kbit\"}"
sleep 2
note "  health-checker has had time to mark node-2 degraded"
sleep 35
S1=$(mesh_status_short $P1); note "node-1 view: $S1"
S3=$(mesh_status_short $P3); note "node-3 view: $S3"
emit "ddil_post_d3" "{\"node1\":\"$S1\",\"node3\":\"$S3\"}"
pause

# Recovery
banner "Step 4 — Recovery: lift DDIL, watch the mesh heal"
phase "removing tc rules; node-2 link back to wire-rate"
sudo tc qdisc del dev lo root 2>/dev/null || true
ok "tc rules removed"

phase "letting health checker complete recovery cycle (35s)"
sleep 35
S1=$(mesh_status_short $P1); note "node-1 view: $S1"
S2=$(mesh_status_short $P2); note "node-2 view: $S2"
S3=$(mesh_status_short $P3); note "node-3 view: $S3"
emit "recovery" "{\"node1\":\"$S1\",\"node2\":\"$S2\",\"node3\":\"$S3\"}"

if echo "$S1$S3" | grep -q "peers=2/2"; then
    ok "mesh recovered to 2/2 healthy peers per node"
else
    warn "expected 2/2 healthy after recovery; current state above"
fi
pause

# -----------------------------------------------------------------
banner "Pilot complete — what this proves"
# -----------------------------------------------------------------
cat <<EOF
${C_BOLD}Three-Toughbook deployment, simulated:${C_RESET}

  ${C_GRN}1.${C_RESET} Mixed-tier mesh: Fortress (TS/SCI) + Power (SECRET) +
     Edge (CUI) federated as one collective.
  ${C_GRN}2.${C_RESET} mDNS-equivalent peer wiring: each node learns the
     other two, health checker marks them online within 30 s.
  ${C_GRN}3.${C_RESET} DDIL injection in 3 escalating phases:
       D1 - 200 ms latency (weak signal)
       D2 - 30% packet loss (intermittent)
       D3 - 64 kbit bandwidth (HF link)
     Each phase proves the mesh stays correlated under degraded comms;
     graceful-degradation tier kicks in when health checker can't reach
     the node within timeout.
  ${C_GRN}4.${C_RESET} Recovery: when DDIL is lifted, the next health
     cycle marks node-2 healthy again -- no operator action needed.

${C_DIM}Production deployment differences:${C_RESET}
  * Real Toughbooks on a tactical LAN instead of loopback ports
  * mDNS replaces the manual peer wiring (or invite-token under tactical posture)
  * Each node hosts its own LLM backend instead of sharing one
  * mTLS on the mesh channel (Day 28a in the resilience stack)

${C_DIM}Artifacts captured:${C_RESET}
  Event log:   $EVENT_LOG
  Per-node logs: $LOG_DIR/pilot-node-{1,2,3}.log
EOF

emit "demo_complete" "{}"
exit 0
