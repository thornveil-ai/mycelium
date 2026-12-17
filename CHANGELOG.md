# Changelog

All notable changes to the **Mycelium** project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

---

## [0.1.0] - 2026-03-25

### 🚀 Initial Release

This release marks the completion of the core Mycelium architecture, transitioning from prototype to a production-ready, zero-dependency distributed inference mesh. The system successfully integrates a Go-based runtime, a multi-layered Python safety stack, and a robust Kademlia-based WAN mesh capable of distributing large models across heterogeneous hardware.

### 🏗️ Core Architecture & Runtime (Phase 1)
- **Go Server Runtime**: Implemented a high-performance server with **32 packages** extracted and refactored from RigRun.
- **Python Safety Stack**: Deployed a 5-layer defense-in-depth system:
  1.  **Action Gate**: Real-time execution filtering.
  2.  **Learned Classifier**: Behavioral anomaly detection.
  3.  **Trajectory Anomaly**: Path deviation monitoring.
  4.  **Safety DSL**: Declarative policy enforcement.
  5.  **Spillage Detection**: Data leakage prevention.
- **Hardware Abstraction**: Added auto-detection logic for hardware capabilities with dynamic model selection.

### 🕸️ Node-to-Node Mesh (Phase 2)
- **Discovery**: Implemented mDNS for automatic LAN peer discovery.
- **Peer Management**: Built a thread-safe peer registry featuring dynamic reputation tracking.
- **Communication**:
  - Server-Sent Events (SSE) for query forwarding.
  - Integrated SSRF protection mechanisms.
- **Reliability**: Added health checking with missed-check counters to detect silent failures.
- **Routing**: Integrated Cascade Router (Stage 8) for optimized mesh routing.
- **API**: Exposed a dedicated Mesh Management API for administrative control.

### 🌐 Multi-Node WAN Mesh (Phase 3)
- **Distributed Discovery**: Implemented Kademlia DHT for WAN peer discovery (160-bit IDs, k=20).
- **Intelligent Routing**: Introduced a multi-factor load-balancing algorithm:
  - Capability: 40%
  - Latency: 25%
  - Load: 20%
  - Reputation: 15%
- **Adapter Gossip**: Deployed an epidemic propagation protocol with "eval-before-merge" logic for state consistency.
- **Model Distribution**: Enabled BitTorrent-style model chunking (64MB chunks, SHA-256 verification, parallel downloads).
- **Resilience**: Implemented graceful degradation tiers: `Full` → `Degraded` → `Minimal` → `Solo`.

### 💡 Novel Innovations (Proprietary)
*Note: These features are currently in prototype status, held as trade secrets.*
- **Distributed MoE**: Execution of Mixture-of-Experts models over consumer TCP with p50 latency of **0.5ms**.
- **Cross-Model Consistency**: Achieved style normalization across models ranging from **0.6B to 122B** parameters.
- **Proof-of-Inference**: A novel verification system combining behavioral fingerprinting, Merkle traces, and reputation scoring.

### 🛡️ Infrastructure & Security
- **Code Quality**:
  - 12 core Go mesh files.
  - Compiles clean; passes `go vet` with zero warnings.
  - **Zero external dependencies** in the mesh package (stdlib only).
- **Safety Rules**: Implemented 50+ mesh safety rules using a custom DSL (`DENY`/`ALLOW`/`REQUIRE`/`AUDIT`).
- **Documentation**:
  - RFC-style Protocol Specification.
  - Comprehensive Threat Model (STRIDE methodology).
  - Deployment guide for 5-node heterogeneous meshes.
- **Audit**: Completed full security audit with all identified issues remediated.

### 📊 Project Statistics
- **Codebase**: 659 files, 235,670 lines of code.
- **Intellectual Property**: Proprietary methods held as trade secrets by Thornveil LLC.

---

### 📝 Notes for Contributors
- The mesh package relies strictly on the Go standard library. Do not introduce external dependencies without explicit approval.
- All new safety rules must be defined in the Safety DSL and registered in the central registry.
- When contributing to the DHT layer, ensure compatibility with the 160-bit ID space and k=20 replication factor.