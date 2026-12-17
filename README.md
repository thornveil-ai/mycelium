# Mycelium

> **Open-Source (Apache-2.0).** Distributed AI mesh with substitute-on-failure inference across heterogeneous nodes.
[![License](https://img.shields.io/badge/license-Apache--2.0-blue)](LICENSE)
[![Version](https://img.shields.io/badge/version-v1.0.0-blue)](https://github.com/thornveil-ai/mycelium/releases)
[![R2I](https://img.shields.io/badge/R2I-compliant-green)](#right-to-integrate-r2i-alignment)
[![NIST 800-53](https://img.shields.io/badge/NIST%20800--53-mapped-blue)](docs/COMPLIANCE-NIST-800-53.md)
[![Public companion](https://img.shields.io/badge/public%20companion-mycelium--overview-blue)](https://github.com/thornveil-ai/mycelium-overview)

A peer-to-peer mesh network that turns heterogeneous devices into nodes in a distributed AI inference system. Discovers peers via mDNS + DHT, routes inference by capability and load, and substitutes on worker failure so generation continues without operator action.

## Quick Start

```bash
# Linux (DEB)
curl -fsSL https://github.com/thornveil-ai/mycelium/releases/latest/download/mycelium.deb -o mycelium.deb
sudo dpkg -i mycelium.deb

# Initialize a node (auto-detects hardware tier + writes mesh.yaml)
mycelium-node init

# Start serving
mycelium-node start

# Verify
curl http://localhost:8094/healthz
curl http://localhost:8094/mesh/status
```

See [docs/OPERATOR-RUNBOOK.md](docs/OPERATOR-RUNBOOK.md) for full deployment guidance.

---

## Right to Integrate (R2I) alignment

> *"If you do not expose your interfaces and your documentation, you will not be able to join the ecosystem."*
> — Secretary of the Army Dan Driscoll, R2I hackathon announcement, 2026-05-05

Mycelium is **R2I-compliant by design**:

* **Exposed APIs** — OpenAI-compatible `/v1/chat/completions` (validated against the EXO Labs OSS client ecosystem), plus `/healthz`, `/mesh/status`, `/mesh/dashboard.json`, `/audit/verify`, `/v1/models`
* **Published documentation** — OpenAPI 3.1.0, operator runbook, threat model, NIST 800-53 controls mapping, STIG-lite checklist; all in `docs/`
* **Vendor-neutral** — any OpenAI-compatible client (rigrun-desktop, OpenAI SDK, LangChain, EXO clients, custom integrations) connects without code changes
* **Modular Open Systems Architecture** — coordinator + workers cleanly separated; OpenAI surface independent of MoE backend; pluggable fallback model + tier ladder
* **Cryptographically auditable** — every chat completion HMAC-chained into a tamper-evident ledger; `GET /audit/verify` returns chain integrity
* **No vendor lock-in** — cosign-signed binaries on GitHub (Linux + Windows + macOS, RPM + DEB + .exe + .dmg); reproducible build; SBOM included

Available for prime integration today. Reach out: `jesse@thornveil.ai`

---

## Overview

Mycelium is a distributed AI inference platform that eliminates single points of failure by routing model inference across a mesh of heterogeneous nodes. Instead of relying on a single GPU server, the network discovers peers via mDNS and DHT, selects the best node for each query based on capability and load, and forwards requests transparently with SSE streaming.

The system implements three trade-secret-grade subsystems (admin review required per [CODEOWNERS](.github/CODEOWNERS)):

1. **Distributed MoE Expert Routing** -- discovers and dispatches expert sub-network computations across mesh peers with predictive prefetching
2. **Cross-Model Style Consistency** -- post-generation normalization ensuring coherent tone and formatting regardless of which node generated the response
3. **Proof-of-Inference (PoI)** -- 3-layer verification (behavioral fingerprinting + Merkle execution traces + economic reputation) proving nodes performed actual computation

---

## Architecture

### 8-Layer Stack

```mermaid
graph TD
    L8[L8 Application Layer<br/>OpenAI-compatible API, Chat, Files]
    L7[L7 Routing and Verification<br/>Cascade Router, PoI, Reputation]
    L6[L6 Style Consistency<br/>Post-generation normalization]
    L5[L5 Expert Orchestrator<br/>Registry, Proxy, Prefetching]
    L4[L4 Transport Layer<br/>HTTP/SSE forwarding, NAT traversal]
    L3[L3 Network Topology<br/>Kademlia DHT, gossip, mDNS]
    L2[L2 Backend Abstraction<br/>Ollama, llama.cpp, SGLang]
    L1[L1 Hardware Detection<br/>GPU/CPU/NPU discovery + tiering]

    L8 --> L7 --> L6 --> L5 --> L4 --> L3 --> L2 --> L1
    L3 -.peer mesh.-> L3
    L7 -.failure.-> Sub[Substitute on worker failure]
```

### Node Architecture

Each node is a self-contained AI inference server providing:

- **Local AI inference** via Ollama or llama.cpp backends
- **7-stage cascade routing** with entropy-based cross-provider escalation
- **Classification-aware memory** with vector search respecting security boundaries
- **DPO/SimPO training pipeline** with A/B testing and model promotion
- **OpenAI-compatible API** (drop-in replacement for `/v1/chat/completions`)
- **JWT/OAuth/MFA authentication** with audit logging
- **Mesh networking** with automatic peer discovery, health checking, and load balancing

### Implementation

```
node/
  go-server/          Go HTTP API server (65K lines, 31 internal packages)
    cmd/serve/        Server entrypoint
    internal/
      mesh/           DHT, gossip, discovery, expert routing, PoI, NAT, style
      router/         7-stage cascade routing with entropy escalation
      backend/        Multi-engine orchestration (Ollama, llama.cpp, SGLang)
      auth/           JWT, MFA, API keys, RBAC
      security/       NIST 800-53 security controls
      confidence/     Multi-signal confidence scoring
      training/       Dataset builder, DPO/SimPO fine-tuning, A/B testing
      memory/         Vector store with classification isolation
      rag/            Hierarchical retrieval-augmented generation
      architect/      LLM-driven mission deployment planning
      server/         HTTP handlers (chat, routing, files, auth, streaming)

  python/             Research prototypes and training scripts
    lib/              Expert server/client, PoI reference, style normalizer
    scripts/          Training orchestrators, scoring, dataset building
```

---

## Key Innovations

### Distributed Expert Routing

The mesh expert system tracks which peers host which model experts via the gossip protocol. When a query arrives, the expert registry locates the best peer for each required expert computation based on load and latency. An expert proxy dispatches computation requests with predictive prefetching -- firing async requests during the attention computation window to hide network latency.

**Go Implementation:** `mesh/expert.go` (registry), `mesh/expert_proxy.go` (proxy + prefetch)
**Python Reference:** `python/lib/expert_server.py` (tensor computation), `python/lib/expert_client.py` (async client)

### Cross-Model Style Consistency

Different nodes may run different model sizes (0.6B to 122B parameters). The style normalizer applies post-generation processing to ensure consistent tone, formatting, and verbosity regardless of which node generated the response. Includes hedging removal, preamble stripping, code block normalization, and verbosity control.

Seamless escalation uses entropy monitoring to detect when a small model is uncertain, transparently handing off to a larger peer node mid-generation.

**Implementation:** `mesh/style.go`

### Proof-of-Inference (PoI)

A 3-layer verification system ensuring mesh nodes perform honest computation:

| Layer | Mechanism | What It Catches |
| :--- | :--- | :--- |
| **1. Behavioral Fingerprinting** | Probe queries with known-good responses | Model substitution (claiming 122B, running 7B) |
| **2. Merkle Execution Traces** | SHA-256 Merkle tree of intermediate activations with challenge/verify paths | Computation shortcuts, cached responses |
| **3. Economic Reputation** | Stake-weighted scoring with spot-checks (1% re-verification rate) | Persistent dishonesty via economic penalty |

Combined score: `fingerprint * 0.3 + trace * 0.3 + reputation * 0.4`

**Implementation:** `mesh/poi.go`

---

## Hardware Tiers

Mycelium automatically detects hardware capabilities and assigns roles:

| Tier | Target Hardware | Model Capacity | Role |
| :--- | :--- | :--- | :--- |
| **Micro** | Raspberry Pi, Mobile | 0.6B - 3B | Edge routing, simple queries |
| **Edge** | Laptop (8GB), Jetson | 3B - 8B | Token generation, classification |
| **Standard** | Desktop GPU (RTX 3060+) | 8B - 14B | General inference |
| **Power** | Workstation (24GB+ VRAM) | 14B - 70B | Complex reasoning, expert hosting |
| **Fortress** | Multi-GPU Server | 70B+ | Heavy inference, training, aggregation |

---

## Mesh Networking

### Discovery
- **LAN:** mDNS advertisement under `_mycelium._tcp.local.` with capability metadata
- **DHT:** Kademlia-based distributed hash table (160-bit node IDs, k=20 buckets)
- **WAN:** UPnP port mapping + STUN (RFC 5389) for NAT traversal
- **Manual:** Direct peer registration for cross-subnet connectivity

### Query Flow

```
[User Query] --> [Cascade Router: Classify Complexity]
       |
       +--> [Simple] --> [Local Inference]
       |
       +--> [Complex] --> [Select Best Peer via Load Balancer]
                |
                +--> [Forward Query via HTTP/SSE]
                |
                +--> [Style Normalize Response]
                |
                +--> [PoI Verification]
                |
                +--> [Return to User]
```

### Adapter Gossip Protocol (AGP)

Nodes share locally-trained LoRA/QLoRA adapters via epidemic gossip:
- Announcements propagate with fanout=3 every 2 minutes
- Adapters include loss metrics, dataset size, and weight hashes
- Receiving nodes evaluate adapters against local test sets
- BitTorrent-style chunked transfer (64MB chunks, SHA-256 verified)

### Model Distribution Protocol (MDP)

Full model files distributed across the mesh:
- Chunked transfer with parallel downloads (4 concurrent, 64MB per chunk)
- SHA-256 per-chunk and full-file verification
- Resume support for interrupted transfers

---

## Security

- **Authentication:** JWT, OAuth/OIDC, API keys, MFA (TOTP)
- **Authorization:** Classification-based access control (UNCLASS through TS)
- **Audit:** HMAC-chained audit logs with tamper detection
- **Encryption:** TLS 1.3 in transit, AES-256-GCM at rest
- **Compliance:** NIST 800-53 Rev 5 security controls implemented
- **PoI Verification:** Cryptographic proof of honest computation

---

## Project Status

| Phase | Status | Description |
| :--- | :--- | :--- |
| **Phase 1: Core Protocol** | Complete | mDNS discovery, DHT, peer registry, health checking |
| **Phase 2: Query Routing** | Complete | 7-stage cascade, SSE forwarding, load balancing, gossip |
| **Phase 3: Distributed Inference** | Complete | Expert registry, computation proxy, prefetching, PoI |
| **Phase 4: Consistency** | Complete | Style normalization, seamless escalation, adapter sharing |
| **Phase 5: WAN Scaling** | Complete | NAT traversal (UPnP + STUN), DHT-based WAN discovery |
| **Phase 6: Production Hardening** | In Progress | End-to-end integration tests, multi-node stress testing |

---

## Intellectual Property

Mycelium contains trade-secret-grade subsystems whose source is owned by Thornveil LLC. Highest-IP areas are gated by admin review in [`.github/CODEOWNERS`](.github/CODEOWNERS): `internal/mesh/expert.go`, `expert_proxy.go`, `coordinator.go` (expert routing); `internal/mesh/style.go` (cross-model normalization); `internal/mesh/poi.go` (verification layer).

See [NOTICE](NOTICE) for third-party algorithm citations.

---

## License

**Proprietary.** Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.

This software is provided for inspection and evaluation only. No copying, modification, distribution, or use in competing products is permitted without a commercial license from Thornveil LLC.

See [LICENSE](LICENSE) for full terms.

For commercial licensing inquiries: licensing@thornveil.ai

---

A Thornveil system. See [other Thornveil systems](https://github.com/thornveil-ai).
