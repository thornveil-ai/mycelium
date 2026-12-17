# Distributed MoE Over Consumer Networks — Solution Design

*Solving the unsolved problem: per-token expert routing over TCP/WiFi between consumer devices.*

---

## Why It's "Impossible" (And Why It's Not)

### The Conventional Wisdom
Datacenter MoE (DeepSpeed, DeepEP) uses all-to-all collectives over InfiniBand (400 Gbps). Consumer networks have 1 Gbps Ethernet or 300 Mbps WiFi. The bandwidth gap is 400-1300x. Therefore consumer MoE is impossible.

### Why The Conventional Wisdom Is Wrong

The conventional approach routes **every token to every expert on every layer** using all-to-all. But MoE models are SPARSE:
- Qwen3.5-122B: 256 experts, only 8 active per token
- That's 3.1% expert utilization per token
- Most experts are idle most of the time

And the data per expert activation is TINY:
- Hidden state: 3072 dimensions × 2 bytes (fp16) = 6KB per token
- Over 1 Gbps Ethernet: 6KB / 125 MB/s = **0.048ms**
- Over 300 Mbps WiFi: 6KB / 37.5 MB/s = **0.16ms**

The problem isn't bandwidth. It's **synchronization** and **prediction**.

---

## The Solution: Predictive Expert Prefetching Over TCP

### Key Insight
Research shows expert activation can be predicted BEFORE the attention block with 94.7% accuracy (ArXiv 2511.10676). If we predict which experts will be needed 1-2 layers ahead, we can prefetch the hidden states to the correct node DURING the attention computation, hiding the network latency entirely.

### Architecture

```
Node A (has experts 0-127)     Node B (has experts 128-255)
        │                               │
        │  1. Token enters layer N       │
        │  2. Router predicts: need      │
        │     experts 3, 47, 131, 200    │
        │                               │
        │  3. Experts 3, 47 are LOCAL    │
        │     → compute immediately      │
        │                               │
        │  4. Experts 131, 200 are on B  │
        │     → send hidden state to B ──│──→ B computes experts 131, 200
        │     (6KB, 0.05ms over LAN)     │
        │                               │
        │  5. While waiting for B:       │
        │     → compute attention for    │
        │       layer N+1 (takes ~5ms)   │
        │                               │
        │  6. B returns results ─────────│──→ merge expert outputs
        │     (6KB, 0.05ms)             │
        │                               │
        │  7. ZERO added latency if      │
        │     prefetch hides in          │
        │     attention compute time     │
```

### The Math

For Qwen3.5-122B-A10B:
- Attention layer compute: ~5-10ms per layer
- Expert compute: ~2-3ms per expert
- Network transfer (6KB over 1Gbps): 0.05ms
- Network transfer (6KB over WiFi): 0.16ms

**If we predict experts 1 layer ahead:**
- Prefetch starts during attention compute (5-10ms window)
- Transfer completes in 0.05-0.16ms
- Expert compute on remote node starts while local attention runs
- Results return in 0.05-0.16ms
- Total added latency: **~0ms** (hidden in attention)

**Even without prediction (worst case):**
- Send hidden state: 0.05ms
- Remote expert compute: 2-3ms
- Return result: 0.05ms
- Total added latency: **~3ms per layer with remote experts**
- 48 layers × 50% remote experts = ~72ms added
- Still under 100ms per token = 10+ tok/s

---

## Implementation Plan

### Phase 1: Expert Registry + Static Placement

```go
// mycelium/node/go-server/internal/mesh/expert_registry.go

type ExpertLocation struct {
    LayerID    int
    ExpertID   int
    NodeID     string
    Address    string  // ip:port
    Latency    time.Duration  // measured ping
}

type ExpertRegistry struct {
    // Maps (layer, expert_id) -> node that hosts it
    locations map[[2]int]*ExpertLocation
    mu        sync.RWMutex
}

// Each node announces which experts it hosts
func (r *ExpertRegistry) RegisterLocal(layerID, expertID int) {}

// Find where an expert lives
func (r *ExpertRegistry) Locate(layerID, expertID int) *ExpertLocation {}
```

### Phase 2: Expert Prefetcher

```python
# mycelium/node/python/lib/expert_prefetcher.py

class ExpertPrefetcher:
    """Predicts expert activations and prefetches hidden states.

    Based on ArXiv 2511.10676: pre-attention expert prediction
    achieves 94.7% accuracy on Qwen3 architecture.
    """

    def __init__(self, expert_registry, prediction_model):
        self.registry = expert_registry
        self.predictor = prediction_model
        self.prefetch_pool = ThreadPoolExecutor(max_workers=8)
        self.pending_prefetches = {}  # {(layer, expert): Future}

    def predict_and_prefetch(self, layer_id, hidden_states):
        """Called BEFORE attention computation.

        Predicts which experts will be needed for the NEXT layer's
        MoE block, and starts prefetching hidden states to remote
        nodes that host those experts.
        """
        next_layer = layer_id + 1
        predicted_experts = self.predictor.predict(hidden_states, next_layer)

        for expert_id in predicted_experts:
            location = self.registry.locate(next_layer, expert_id)
            if location.is_remote:
                # Start async prefetch during attention computation
                future = self.prefetch_pool.submit(
                    self._send_hidden_state,
                    location, hidden_states, next_layer, expert_id
                )
                self.pending_prefetches[(next_layer, expert_id)] = future

    def get_remote_result(self, layer_id, expert_id):
        """Called AFTER attention, when the expert result is needed.

        If prefetch completed during attention, returns immediately.
        If not, waits for the result (adds latency).
        """
        key = (layer_id, expert_id)
        if key in self.pending_prefetches:
            return self.pending_prefetches.pop(key).result()
        else:
            # Misprediction — need synchronous fetch
            location = self.registry.locate(layer_id, expert_id)
            return self._send_hidden_state_sync(location, ...)
```

### Phase 3: Expert Compute Server

Each node runs an expert compute endpoint:

```python
# mycelium/node/python/lib/expert_server.py

class ExpertServer:
    """Serves expert computation requests from peer nodes.

    Receives hidden states, runs through local expert weights,
    returns the expert output. Lightweight — just a matrix multiply.
    """

    def __init__(self, model, hosted_experts):
        self.model = model
        self.experts = hosted_experts  # {(layer, expert_id): expert_weights}

    async def compute_expert(self, request):
        """HTTP endpoint: POST /expert/compute

        Input: {layer_id, expert_id, hidden_state (6KB)}
        Output: {expert_output (6KB)}
        Latency: ~2-3ms compute + network round trip
        """
        layer = request.layer_id
        expert = request.expert_id
        hidden = torch.frombuffer(request.hidden_state, dtype=torch.float16)

        # Run through gate_proj, up_proj, activation, down_proj
        output = self.experts[(layer, expert)].forward(hidden)

        return ExpertResponse(output=output.tobytes())
```

### Phase 4: Expert Placement Optimizer

Decide which node hosts which experts based on:
- Available VRAM per node
- Network latency between nodes
- Historical expert activation patterns (some experts are "hotter")
- Load balancing

```python
# mycelium/node/python/lib/expert_placement.py

class ExpertPlacementOptimizer:
    """Assigns experts to nodes to minimize total inference latency.

    Hot experts (frequently activated) should be on the fastest node.
    Co-activated experts should be on the same node.
    Expert groups should be balanced across nodes by VRAM.
    """

    def optimize(self, nodes, expert_stats, latency_matrix):
        """Returns optimal expert-to-node assignment.

        Uses greedy bin packing with latency-weighted affinity.
        """
        # Sort experts by activation frequency (hot → cold)
        # Assign hottest experts to node with most VRAM
        # Co-locate experts that frequently activate together
        # Balance VRAM usage across nodes
        pass

    def should_migrate(self, current_placement, new_stats):
        """Check if experts should be moved based on changing patterns."""
        # If activation patterns shifted significantly,
        # trigger migration of hot experts to faster nodes
        pass
```

### Phase 5: Graceful Degradation

When a node hosting experts goes offline:

```python
class ExpertFallback:
    """Handles missing experts when nodes disconnect.

    Options (in priority order):
    1. Route to another node that has a copy (if replicated)
    2. Use the shared expert (every MoE layer has one)
    3. Skip the expert and scale remaining expert outputs
    4. Fall back to a smaller local-only model
    """

    def handle_missing_expert(self, layer_id, expert_id, hidden_state):
        # Try replica first
        replicas = self.registry.get_replicas(layer_id, expert_id)
        if replicas:
            return self.fetch_from_replica(replicas[0], hidden_state)

        # Fall back to shared expert
        shared = self.model.get_shared_expert(layer_id)
        if shared:
            return shared.forward(hidden_state)

        # Last resort: scale remaining outputs
        return None  # Caller scales other experts by N/(N-1)
```

---

## Latency Budget Analysis

### Best Case (Gigabit LAN, expert prediction hits)

| Step | Time |
|------|------|
| Expert prediction | 0.5ms (runs during previous layer) |
| Prefetch hidden state to remote | 0.05ms (hidden in attention) |
| Remote expert compute | 2ms (runs in parallel with local) |
| Return result | 0.05ms |
| **Added latency per layer** | **~0ms** (fully hidden) |
| **Added latency per token (48 layers)** | **~0ms** |

### Average Case (Gigabit LAN, 95% prediction accuracy)

| Step | Time |
|------|------|
| 95% of remote experts prefetched | 0ms added |
| 5% mispredictions need sync fetch | 3ms each |
| Average remote experts per layer: 4 | 4 × 5% × 3ms = 0.6ms |
| **Added latency per token (48 layers)** | **~29ms** |
| **Impact on tok/s** | 105 → ~85 tok/s |

### Worst Case (WiFi 300Mbps, no prediction)

| Step | Time |
|------|------|
| Send hidden state | 0.16ms |
| Remote expert compute | 3ms |
| Return result | 0.16ms |
| Per remote expert call | 3.32ms |
| 4 remote experts per layer × 48 layers | 637ms |
| **Added latency per token** | **~640ms** |
| **Impact on tok/s** | 105 → ~1.5 tok/s |

**Conclusion: Expert prediction is ESSENTIAL for WiFi. Over LAN, it's optional but still valuable.**

---

## What To Build First

1. **Expert compute server** — HTTP endpoint that receives hidden state, returns expert output
2. **Expert registry** — which node has which experts
3. **Two-node test** — split a model's experts across 2 machines on a LAN, measure latency
4. **Expert predictor** — implement pre-attention prediction (ArXiv 2511.10676)
5. **Prefetcher** — async prefetch during attention window
6. **Placement optimizer** — assign experts to nodes intelligently
7. **Graceful fallback** — handle node disconnection

Step 1-3 is a weekend prototype. Steps 4-7 are the production system.

---

## Why This Hasn't Been Done

1. **Datacenter mindset** — researchers have InfiniBand, so they optimize for InfiniBand
2. **All-to-all assumption** — existing frameworks assume every token talks to every node every layer
3. **No prediction integration** — expert prediction papers and distributed inference papers are separate research communities
4. **No one tried** — the hidden state is 6KB and LAN latency is 0.05ms. The math works. No one just... did it.

The key insight: **you don't need InfiniBand if you predict where tokens are going and prefetch during attention.** The attention computation (~5-10ms) is a FREE prefetch window that existing distributed MoE systems waste.

---

*This design will be prototyped in `mycelium/node/` and results used to refine the proprietary design.*
