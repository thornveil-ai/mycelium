# Phase 2 Design — Node-to-Node Mesh

*The first connection. Two nodes become a mesh.*

---

## Goal

Connect two Mycelium nodes so that:
1. Each node discovers the other automatically
2. Queries that exceed local capability route to the peer
3. Streaming responses relay transparently
4. The user doesn't know which node answered

## What To Build

### 2.1 Node Advertisement (mDNS)

Each node broadcasts on the local network:
```
_mycelium._tcp.local.
  TXT: node_id=<uuid>, model=<name>, context=<int>, tps=<float>, classification=<level>
```

Implementation: Go `mdns` library in a new `internal/mesh/` package.

### 2.2 Peer Registry

```go
type Peer struct {
    NodeID          string
    Address         string    // ip:port
    Model           string    // "Qwen3.5-122B-A10B"
    Quantization    string    // "GPTQ-Int4"
    ContextWindow   int       // 250000
    ThroughputTPS   float64   // 105.0
    Classification  string    // "CUI"
    Load            float64   // 0.0-1.0
    LastSeen        time.Time
    Reputation      float64   // 0.0-1.0
}

type PeerRegistry struct {
    peers map[string]*Peer
    mu    sync.RWMutex
}
```

### 2.3 Query Forwarding

When the local router decides a query should go to a peer:
1. Open SSE connection to peer's `/v1/chat/completions` endpoint
2. Forward the request (current turn only, not full context)
3. Stream the response back to the original client
4. Log the routing decision for training

```go
// internal/mesh/forwarder.go
func (f *Forwarder) ForwardQuery(ctx context.Context, peer *Peer, req *ChatRequest) (*SSEStream, error)
```

### 2.4 Router Integration

Extend the existing 7-stage cascade router with a Stage 8: **Mesh Routing**

```go
// If local model can't handle the query AND peers are available:
if decision.Tier > localTier && len(peerRegistry.GetCapable(decision.Tier)) > 0 {
    peer := peerRegistry.SelectBest(decision)
    return forwarder.ForwardQuery(ctx, peer, req)
}
```

### 2.5 Health Checking

Each node pings its peers every 30 seconds:
```
GET /health → 200 OK with load metrics
```

Failed health checks mark peers as offline. Auto-recovery when they come back.

## Files To Create

```
go-server/internal/mesh/
    mesh.go          // Package docs, types
    discovery.go     // mDNS advertisement + listener
    registry.go      // Peer registry (thread-safe)
    forwarder.go     // Query forwarding via SSE
    health.go        // Peer health checking
    router_hook.go   // Integration with existing cascade router
```

## Test Plan

1. Run two nodes on the same LAN (different ports)
2. Node A has a 122B model, Node B has a 4B model
3. Send a complex query to Node B
4. Verify it routes to Node A transparently
5. Kill Node A — verify Node B answers locally (degraded quality)
6. Restart Node A — verify routing resumes

## What This Unlocks

Once two nodes can talk, everything else follows:
- Add more nodes → mesh grows organically
- Add DHT → nodes find each other across networks
- Add adapter gossip → mesh learns collectively
- Add Mission Architect → auto-deploy to any number of nodes
