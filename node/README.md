# Mycelium Node — Phase 1 Runtime

The self-contained AI inference node that forms the basis of the Mycelium mesh.

## What This Is

A single Mycelium node provides:
- **Local AI inference** on any hardware (GPU, CPU, NPU)
- **5-layer safety stack** (action gate, learned classifier, trajectory anomaly, safety DSL, spillage detection)
- **7-method self-training pipeline** (DPO, SimPO, GRPO+DAPO, Iterative DPO-VP, AERO, SAPO, On-policy DPO)
- **Intelligent query routing** (7-stage cascade with entropy-based escalation)
- **Classification-aware memory** (vector search respects security boundaries)
- **OpenAI-compatible API** (drop-in replacement for any AI client)

This is Phase 1 of Mycelium — a standalone node. Phase 2 adds node-to-node communication to form the mesh.

## Architecture

```
go-server/          Go HTTP API server (31 internal packages)
  cmd/serve/        Server entrypoint
  internal/
    auth/           JWT, MFA, API keys, RBAC (44 NIST 800-53 controls)
    backend/        Multi-engine orchestration (SGLang, llama.cpp)
    router/         7-stage cascade routing with entropy escalation
    confidence/     8-signal confidence scoring
    security/       75+ files implementing NIST controls
    training/       Dataset builder, fine-tuning, A/B testing
    memory/         Vector store with classification isolation
    rag/            Retrieval-augmented generation (A-RAG hierarchical)
    research/       Multi-wave research with credibility scoring
    server/         HTTP handlers (chat, elite, routing, files, auth)
    ...

python/             Python safety & training stack
  bin/
    claude-proxy.py         Selective-buffer streaming proxy
    reward-service.py       Skywork reward model server
    health-monitor.sh       Service health monitoring
    overnight-scheduler.sh  Nightly data generation
  lib/
    action_gate.py          Layer 1: Regex safety rules
    ts_guard.py             Layer 2: Learned TF-IDF classifier
    traj_ad.py              Layer 3: Markov trajectory anomaly
    safety_dsl.py           Layer 4: Declarative ALLOW/DENY/REQUIRE/AUDIT
    argus_spillage.py       Layer 5: Classification spillage detection
    drift_detector.py       Goal drift monitoring
    anomaly_tracker.py      Runtime anomaly detection
    session_state.py        Per-session state management
  scripts/
    overnight_pipeline.sh   8-step training orchestrator
    train_dpo.py            DPO training
    train_simpo.py          SimPO training
    train_grpo.py           GRPO + DAPO Clip-Higher
    train_iterative_dpo.py  Iterative DPO with verifiable rewards
    train_aero.py           AERO (48% compute reduction)
    train_funprm.py         Per-function process rewards
    train_on_policy_dpo.py  On-policy DPO (no downtime)
    meta_improver.py        Self-modifying pipeline (Hyperagents-inspired)
    code_scorer.py          Execution sandbox + adaptive scoring
    score_conversations.py  Reward model scoring
    build_dpo_dataset.py    RAFT filtering + curriculum ordering
    best_of_n.py            Preference pair generation
    ...
  config/
    safety-rules.yaml       V1 safety rules
    safety-rules-v2.yaml    V2 declarative DSL rules (73 rules)
    nist-gpai-compliance.yaml  NIST AI RMF mapping
```

## Quick Start

### Prerequisites
- NVIDIA GPU (8GB+ VRAM) or CPU with 16GB+ RAM
- Python 3.12+
- Go 1.24+ (for building the server)

### Install
```bash
# Build the Go server
cd go-server
go build -o mycelium-node ./cmd/serve

# Set up Python environment
python3 -m venv .venv
source .venv/bin/activate
pip install sglang unsloth trl transformers torch

# Download a model (auto-selects based on your hardware)
# TODO: Phase 2 adds auto-detection and auto-download
```

### Run
```bash
# Start inference engine (adjust model for your hardware)
python3 -m sglang.launch_server --model-path <model> --port 8080

# Start the node server
./mycelium-node -port 8787

# Start the safety proxy
python3 python/bin/claude-proxy.py
```

## Origin

This node runtime was extracted from [RigRun](https://github.com/jeranaias/rigrun), a self-improving AI assistant built for sensitive environments. The desktop app components were removed; what remains is the pure server-side inference, safety, and training stack — the foundation for a distributed mesh.

## License

Proprietary. Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved. See [LICENSE](../LICENSE).
