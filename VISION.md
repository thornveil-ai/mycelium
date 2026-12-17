# Mycelium — Distributed Adaptive AI Mesh

**Version**: 0.1 (Vision Document)
**Date**: 2026-03-24
**Authors**: Jesse Morgan (Thornveil LLC) + collaborator
**Status**: Design Phase

---

## One-Line Summary

A peer-to-peer AI network where models automatically adapt to device constraints and mission requirements, with no central point of failure, no cloud dependency, and no configuration required from end users.

---

## The Problem

The current AI deployment model is centralized. Every major AI system depends on cloud data centers — single points of failure that require constant connectivity, create surveillance vectors, and collapse entirely when the network goes down.

This model fails for:
- **Military operations** where connectivity is contested or denied
- **Disaster response** where infrastructure is destroyed
- **Privacy-sensitive work** where data cannot leave the premises
- **Developing regions** where broadband doesn't exist
- **Any scenario** where resilience matters more than peak performance

The internet was designed to survive nuclear strikes by having no center. AI infrastructure should follow the same principle.

---

## The Vision

Mycelium is an invisible mesh of AI nodes that self-organizes, self-adapts, and self-improves — without any central server, cloud dependency, or user configuration.

### Core Principles

1. **No center.** Every node is equal. Any node can go down. The mesh survives.
2. **No configuration.** Users ask questions. The mesh figures out which node, which model, which quantization.
3. **No data exfiltration.** Data stays on-device by default. Queries route; raw data doesn't.
4. **No connectivity requirement.** Every node works standalone. The mesh makes it better, not possible.
5. **No capability floor.** A $50 Raspberry Pi and a $10,000 GPU server participate in the same mesh. Each gets the best AI it can run.
6. **No static deployment.** A Mission Architect analyzes the use case and auto-generates the perfect package for every device in the deployment.

---

## Architecture Overview

### 8-Layer Stack

```
Layer 8: Mission Architect (CONUS/HQ — runs once to generate deployment packages)
Layer 7: Mission Profiles (predefined configs for common use cases)
Layer 6: Adaptive Model Fitting (auto-quantize, auto-context, auto-prune)
Layer 5: Distributed Routing (cross-node query routing by capability)
Layer 4: Federated Training (share adapters, not data)
Layer 3: Safety & Trust (per-node safety stack, node reputation)
Layer 2: P2P Transport (mesh networking, DHT, model distribution)
Layer 1: Node Runtime (local inference engine + model store)
```

---

## Layer 1: Node Runtime

The foundation. Each device runs a self-contained inference engine.

### What It Does
- Detects local hardware (GPU type, VRAM, RAM, CPU, NPU, storage)
- Loads the appropriate model and quantization for the hardware
- Serves an OpenAI-compatible API locally
- Provides health monitoring and auto-recovery
- Maintains an encrypted model store with provenance verification

### Implementation
- Based on RigRun's architecture (SGLang, llama.cpp, or ONNX depending on hardware)
- Supports: NVIDIA GPU (CUDA), Apple Silicon (Metal), Qualcomm NPU, Intel iGPU, ARM CPU
- Model formats: GGUF (CPU/small GPU), GPTQ (NVIDIA), AWQ, FP8, NVFP4, ONNX (NPU)
- Auto-selects engine based on hardware detection

### Hardware Tiers

| Tier | Example Device | RAM | Model Size | Context | Latency |
|------|---------------|-----|-----------|---------|---------|
| **Micro** | Raspberry Pi 5, phone | 4-8GB | 0.6-1.7B Q4 | 2K | 500ms+ |
| **Edge** | Laptop, tablet | 8-16GB | 4-8B Q4 | 8K | 100-300ms |
| **Standard** | Desktop, workstation | 16-32GB | 14-30B Q4/FP8 | 32K | 50-100ms |
| **Power** | GPU workstation | 24-48GB | 30-72B FP8 | 64K | 20-50ms |
| **Fortress** | Multi-GPU server | 96GB+ | 122B+ GPTQ | 250K+ | 10-30ms |
| **Cluster** | Multi-node | Distributed | 400B+ distributed MoE | 1M+ | Variable |

---

## Layer 2: P2P Transport

The networking layer that connects nodes into a mesh.

### What It Does
- Node discovery via mDNS (local network) and DHT (wide area)
- Encrypted peer connections (WireGuard, Noise protocol, or TLS 1.3)
- Streaming inference forwarding (SSE relay between nodes)
- Model chunk distribution (BitTorrent-style for large models)
- Adapter gossip (share LoRA weights across the mesh)

### Protocols

**Node Advertisement Protocol (NAP)**
Each node periodically broadcasts:
```json
{
  "node_id": "a3f7...c912",
  "capabilities": {
    "model": "Qwen3.5-122B-A10B",
    "quantization": "GPTQ-Int4",
    "context_window": 250000,
    "throughput_tps": 105,
    "languages": ["en", "ar", "zh"],
    "tools": ["code", "search", "translate", "summarize"],
    "classification_ceiling": "CUI"
  },
  "load": {
    "active_requests": 2,
    "vram_free_pct": 12,
    "queue_depth": 0
  },
  "uptime_hours": 847,
  "reputation_score": 0.97
}
```

**Query Routing Protocol (QRP)**
When a query exceeds local capability:
1. Hash the query complexity assessment
2. Look up capable nodes in the DHT
3. Select based on: capability match → latency → load → reputation
4. Forward query (NOT context — just the current turn)
5. Stream response back to origin node
6. Origin node caches routing decision for similar future queries

**Model Distribution Protocol (MDP)**
When a node needs a new model:
1. Request model hash from DHT
2. Identify nodes that have the model
3. Download chunks from multiple peers simultaneously
4. Verify SHA-256 per chunk
5. Assemble and verify full model hash
6. Register in local model store

**Adapter Gossip Protocol (AGP)**
For federated learning:
1. Node trains LoRA adapter locally (overnight pipeline)
2. Broadcasts adapter metadata: {method, loss, dataset_size, domain}
3. Interested nodes request the adapter weights (2-5MB)
4. Receiving node evaluates adapter on local test set
5. If improvement > threshold: merge via weighted average
6. Propagation follows epidemic/gossip model — exponential spread of good adapters

---

## Layer 3: Safety & Trust

Every node enforces safety independently. No central authority.

### Per-Node Safety Stack
Inherited from RigRun's 5-layer architecture:
1. **Action Gate** — regex rules, hot-reloadable YAML
2. **Learned Classifier** — TF-IDF + logistic regression on local blocked-actions log
3. **Trajectory Anomaly Detection** — Markov chain on tool-call sequences
4. **Declarative Safety DSL** — ALLOW/DENY/REQUIRE/AUDIT rules
5. **Classification Spillage Detection** — 3-tier content analysis

### Node Reputation System
- Nodes score each other based on: response quality, uptime, routing honesty
- Reputation propagates through the mesh via gossip
- Low-reputation nodes get fewer routed queries
- Sybil resistance via proof-of-inference (verifiable computation)
- New nodes start with neutral reputation, build trust over time

### Trust Tiers
- **Trusted** (reputation > 0.9): Can receive CUI queries, participate in federated training
- **Standard** (0.5-0.9): Can receive UNCLASSIFIED queries, limited routing
- **Untrusted** (< 0.5): Isolated, must rebuild reputation
- **Banned** (flagged by multiple trusted nodes): Excluded from mesh

---

## Layer 4: Federated Training

The mesh gets smarter collectively without sharing private data.

### How It Works
1. Each node runs RigRun's overnight training pipeline on its own conversations
2. Training produces LoRA adapters (2-5MB, no raw data)
3. Adapters are shared via the Adapter Gossip Protocol
4. Receiving nodes evaluate adapters on local test sets
5. Good adapters merge into the node's active model
6. The meta-improver (Hyperagents-inspired) tracks which adapters improve which domains

### Privacy Guarantees
- Raw conversation data NEVER leaves the node
- Only adapter weights (model deltas) are shared
- Differential privacy can be applied to adapters before sharing
- Nodes can opt out of federated training entirely

### Specialization Emergence
Over time, nodes naturally specialize:
- A legal office's node develops strong legal reasoning
- A medical clinic's node develops strong triage capability
- These specializations propagate to other nodes that need them
- The mesh develops collective expertise greater than any single node

---

## Layer 5: Distributed Routing

Intelligent query routing across the mesh.

### Routing Decision Flow
```
User asks a question
    │
    ▼
Local complexity assessment (0.6B classifier, <5ms)
    │
    ├─ Simple → Answer locally (no network needed)
    │
    ├─ Medium → Check local model capability
    │     ├─ Can handle → Answer locally
    │     └─ Cannot → Route to nearest capable node
    │
    └─ Complex → Find best node in mesh
          ├─ Query DHT for capable nodes
          ├─ Select by: capability > latency > load > reputation
          ├─ Forward query (current turn only)
          ├─ Stream response back
          └─ Cache routing decision for similar queries
```

### Classification-Aware Routing
- UNCLASSIFIED queries: route to any node
- CUI queries: route only to CUI-cleared nodes
- SECRET queries: local only (never routed)
- Classification travels WITH the query as metadata
- Receiving node verifies its own clearance before accepting

### Graceful Degradation
- All nodes available: best possible answers
- Some nodes down: slightly reduced quality on complex queries
- Most nodes down: local-only mode, simpler answers
- All nodes down except one: standalone operation (RigRun solo mode)
- NEVER "service unavailable" — always an answer, quality scales with resources

---

## Layer 6: Adaptive Model Fitting

Automatic model selection and optimization for any hardware.

### Auto-Detection Pipeline
```
Detect hardware → Select model family → Choose quantization → Set context → Configure tools
```

### Decision Matrix

| Available VRAM/RAM | Model | Quantization | Context |
|-------------------|-------|-------------|---------|
| 2-4 GB | 0.6B | Q2_K | 1K |
| 4-8 GB | 1.7-4B | Q4_K_M | 2-4K |
| 8-16 GB | 4-8B | Q4_K_M / Q6_K | 4-8K |
| 16-24 GB | 8-14B | Q6_K / FP8 | 8-32K |
| 24-48 GB | 14-30B | FP8 / GPTQ | 32-64K |
| 48-96 GB | 30-122B | GPTQ / FP8 | 64-250K |
| 96 GB+ | 122B+ | Full precision | 250K+ |

### Dynamic Re-Fitting
- If VRAM usage exceeds 90%: auto-reduce context window
- If new GPU detected (eGPU, cloud burst): auto-upgrade model
- If model quality drops below threshold: request better model from mesh
- If storage permits: pre-cache multiple quantizations for hot-swap

### LoRA Adapter Selection
Based on detected use case:
- Code-heavy usage → load code LoRA
- Translation-heavy → load language LoRA
- Medical context → load medical LoRA
- Multiple LoRAs can stack (PEFT supports this)

---

## Layer 7: Mission Profiles

Pre-configured templates for common deployment patterns.

### Standard Profiles

**INFANTRY_PATROL**
- Devices: 4-8 ruggedized tablets/phones
- Models: 1.7-4B Q4 per device
- Capabilities: Translation, reporting, reference lookup
- Network: Mesh radio, no internet
- Classification: CUI
- Duration: Hours to days

**BATTALION_TOC**
- Devices: 2-4 laptops + 1 server
- Models: 8B on laptops, 30B on server
- Capabilities: Full suite + document analysis + planning
- Network: Tactical LAN + intermittent satellite
- Classification: SECRET (local only)
- Duration: Days to weeks

**HUMANITARIAN_RESPONSE**
- Devices: 5-20 mixed (phones, tablets, laptops, portable server)
- Models: 0.6B-30B range based on device
- Capabilities: Translation, triage, logistics, reporting
- Network: Starlink + local WiFi mesh
- Classification: UNCLASSIFIED
- Duration: Weeks to months

**CORPORATE_OFFICE**
- Devices: 1 server + N employee laptops
- Models: 122B on server, 4B on laptops
- Capabilities: Full suite + domain-specific RAG
- Network: Office LAN + VPN
- Classification: Proprietary/confidential
- Duration: Permanent

**RESEARCH_CELL**
- Devices: Multi-GPU cluster
- Models: 400B+ distributed across nodes
- Capabilities: Deep analysis, long-context research, code generation
- Network: High-bandwidth LAN
- Classification: Variable
- Duration: Project-based

### Custom Profiles
The Mission Architect (Layer 8) generates custom profiles from mission documents.

---

## Layer 8: Mission Architect

The meta-AI that designs and builds deployment packages.

### Input
A single document describing the mission:
- Who (personnel count, roles, technical skill level)
- What (tasks to accomplish)
- Where (environment, connectivity, climate)
- When (duration, timeline)
- With what (available hardware)
- Security (classification level, data handling requirements)
- Languages (operational languages needed)
- Domain (medical, legal, military, engineering, general)

### Processing Pipeline

**Stage 1: Mission Analysis**
A frontier model (runs on CONUS/HQ hardware with internet) reads the document and extracts structured requirements:
- Required capabilities (translate, analyze, generate, classify, triage)
- Language requirements (base + domain vocabulary)
- Hardware inventory and constraints
- Network topology
- Security requirements
- Domain knowledge needed
- User personas and skill levels

**Stage 2: Architecture Design**
Maps requirements to mesh architecture:
- Which profile template fits closest
- How many node tiers needed
- Which models for each tier
- What quantization fits each device
- How nodes connect and route
- What LoRA adapters needed (language, domain)
- What RAG collections to pre-build

**Stage 3: Knowledge Packaging**
Prepares domain-specific content:
- Downloads and embeds relevant reference documents
- Generates domain vocabulary packs
- Creates system prompts tailored to each role
- Builds few-shot examples for common tasks
- Pre-computes embedding indices for RAG
- Generates safety rules specific to the mission

**Stage 4: Model Preparation**
For each device in the deployment:
- Selects base model from library
- Applies quantization to fit hardware
- Merges relevant LoRA adapters
- Configures context window and tools
- Sets routing rules and mesh config
- Creates auto-installer

**Stage 5: Validation**
Before handoff:
- Simulates the mesh on CONUS hardware
- Runs test queries for every identified task type
- Verifies language quality with bilingual test sets
- Verifies offline capability
- Verifies classification enforcement
- Stress-tests with simulated node failures
- Generates confidence report

**Stage 6: Package Assembly**
Output: one folder per device, each containing:
```
device-name/
  install.sh (or install.bat or install.apk)
  models/
    base-model.gguf (or .gptq, .fp8)
    adapters/
      language-lora.safetensors
      domain-lora.safetensors
  config/
    mesh.yaml (node roles, routing rules)
    safety-rules.yaml (mission-specific)
    system-prompts/ (per-role prompts)
  data/
    rag-index/ (pre-embedded reference docs)
    vocabulary/ (domain terms)
    templates/ (report templates, forms)
  runtime/
    engine binary (platform-specific)
    node runtime
  tests/
    validation-suite.json (self-test on arrival)
```

Total package: typically 2-30GB per device depending on model size.

### Zero-Touch Deployment
Each package is a self-contained installer:
1. Plug USB into device (or AirDrop, or transfer via tactical network)
2. Run `install.sh`
3. Installer detects hardware, verifies compatibility, installs everything
4. Runs self-test suite
5. Registers on mesh (if other nodes are reachable)
6. Ready for use

No questions asked. No configuration. No technical skill required.

---

## End-State Vision

### What Users Experience
- One app. One input box. Ask anything. Get the best answer available.
- Works offline. Works in a mesh. Works on any device.
- Never says "service unavailable." Always gives the best answer it can.
- Gets smarter over time without anyone doing anything.
- Data never leaves their device unless they choose.

### What Operators Experience
- Upload a mission document. Get deployment packages.
- Plug packages into devices. They work.
- Monitor mesh health from any node.
- No IT support needed forward of CONUS.

### What The Network Achieves
- Resilient AI capability that survives connectivity loss, node failure, and contested environments
- Collective intelligence that improves across the mesh without centralizing data
- Automatic adaptation to any hardware from phones to GPU clusters
- Security by architecture, not by policy — classification enforcement is built into every node
- True democratization of AI — a $50 device participates in the same mesh as a $50,000 server

---

## Development Roadmap

### Phase 1: Single Node (DONE — this is RigRun)
- [x] Local inference on consumer GPU
- [x] Safety stack (5 layers)
- [x] Self-training pipeline (7 methods)
- [x] Auto hardware detection
- [x] Tool-call support

### Phase 2: Node-to-Node (first mesh)
- [ ] Node advertisement protocol
- [ ] Query routing between 2 nodes
- [ ] Streaming SSE relay
- [ ] Basic reputation tracking
- [ ] Classification-aware routing

### Phase 3: Multi-Node Mesh
- [ ] DHT-based node discovery
- [ ] Load-balanced routing
- [ ] Adapter gossip protocol
- [ ] Model distribution protocol
- [ ] Graceful degradation

### Phase 4: Mission Architect
- [ ] Mission document analyzer
- [ ] Hardware-to-model mapper
- [ ] Knowledge packager
- [ ] Package builder + validator
- [ ] Zero-touch installer

### Phase 5: Production Hardening
- [ ] Proof-of-inference (verifiable computation)
- [ ] Sybil resistance
- [ ] Multi-platform support (Windows, Linux, macOS, Android, iOS)
- [ ] Distributed MoE (experts across nodes)
- [ ] Mesh observability dashboard

---

## Technology Stack (Planned)

| Component | Technology |
|-----------|-----------|
| Node runtime | SGLang / llama.cpp / ONNX Runtime (auto-selected) |
| P2P networking | libp2p or custom over WireGuard |
| Node discovery | mDNS (local) + Kademlia DHT (wide area) |
| Model distribution | BitTorrent protocol adaptation |
| Federated training | Unsloth + TRL + custom gossip |
| Safety | RigRun 5-layer stack |
| Mission Architect | Frontier model + packaging scripts |
| Installer | Platform-specific (bash/PowerShell/APK) |
| API | OpenAI-compatible (every node speaks the same API) |

---

## Key Differentiators vs. Existing Solutions

| Feature | Mycelium | Ollama | vLLM/SGLang | Cloud AI |
|---------|----------|--------|-------------|----------|
| P2P mesh | Yes | No | No | No |
| Auto-adapt to hardware | Yes | Manual | Manual | N/A |
| Works offline | Yes | Yes | Yes | No |
| Federated training | Yes | No | No | No |
| Mission-driven deployment | Yes | No | No | No |
| Zero-config for users | Yes | No | No | Yes |
| No data exfiltration | Yes | Yes | Yes | No |
| Classification-aware | Yes | No | No | No |
| Graceful degradation | Yes | No | No | No |
| Self-improving mesh | Yes | No | No | No |

---

## Inspiration

*"A mycelium network has no brain, no center, no single point that, if destroyed, would collapse the system. It's been running distributed intelligence for 450 million years. We're just building the software version."*

---

## License

TBD — likely dual license: open core + commercial for enterprise/government deployments.

---

*This is a living document. Updated as the design evolves.*
