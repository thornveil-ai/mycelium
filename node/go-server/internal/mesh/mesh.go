// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package mesh provides peer-to-peer node discovery, health checking, query
// forwarding, and routing for the Mycelium mesh network.
//
// Two nodes become a mesh. Each node advertises its capabilities via mDNS on
// the local network under the _mycelium._tcp.local. service. When a query
// exceeds local capability, the mesh layer selects a capable peer and forwards
// the request transparently, streaming the SSE response back to the original
// caller.
//
// # Architecture
//
//   - Discovery: mDNS advertisement and listener via hashicorp/mdns.
//   - Registry: Thread-safe peer registry with capability queries and auto-expiry.
//   - Forwarder: HTTP/SSE query forwarding with latency measurement.
//   - Health: Background health checker with missed-check counters.
//   - RouterHook: Stage 8 integration with the existing cascade router.
//
// # Usage
//
//	cfg := mesh.DefaultConfig("node-abc-123")
//	m, err := mesh.New(ctx, cfg, slog.Default())
//	if err != nil {
//	    log.Fatal(err)
//	}
//	defer m.Stop()
//
//	// The mesh discovers peers automatically via mDNS.
//	// Query forwarding is available through the Forwarder.
//	peer := m.Registry().SelectBest("complex", "CUI")
//	if peer != nil {
//	    resp, err := m.Forwarder().Forward(ctx, peer, req)
//	    // stream resp back to caller...
//	}
package mesh

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"
)

// ============================================================================
// CORE TYPES
// ============================================================================

// Peer represents a remote Mycelium node in the mesh network.
// Each peer advertises its capabilities so that queries can be routed
// to the most suitable node.
type Peer struct {
	// NodeID is the unique identifier for this node (UUID).
	NodeID string `json:"node_id"`

	// Address is the reachable endpoint in "host:port" format.
	Address string `json:"address"`

	// Model is the name of the model running on this node (e.g. "Qwen3.5-122B-A10B").
	Model string `json:"model"`

	// Quantization is the quantization scheme (e.g. "GPTQ-Int4", "FP16").
	Quantization string `json:"quantization"`

	// ContextWindow is the maximum context length in tokens.
	ContextWindow int `json:"context_window"`

	// ThroughputTPS is the measured throughput in tokens per second.
	ThroughputTPS float64 `json:"throughput_tps"`

	// Classification is the data classification level (e.g. "CUI", "UNCLASS").
	Classification string `json:"classification"`

	// Load is the current load factor from 0.0 (idle) to 1.0 (saturated).
	Load float64 `json:"load"`

	// LastSeen is the last time this peer was confirmed reachable.
	LastSeen time.Time `json:"last_seen"`

	// Reputation is a quality score from 0.0 to 1.0, updated over time
	// based on successful query handling and response quality.
	Reputation float64 `json:"reputation"`

	// MissedChecks tracks consecutive failed health checks.
	// After MaxMissedChecks the peer is considered offline.
	MissedChecks int `json:"missed_checks"`

	// Languages is the set of ISO 639-1 codes the peer advertises
	// (e.g. ["en", "tl", "zh"]). Used by the multi-language
	// capability-aware router to pick the best peer for a
	// language-specific request.
	Languages []string `json:"languages,omitempty"`
}

// MaxMissedChecks is the number of consecutive failed health checks before
// a peer is marked offline. Set to 3 per the Phase 2 design spec.
const MaxMissedChecks = 3

// IsOnline returns true if the peer was seen within the given timeout
// AND has not exceeded the maximum missed health checks.
func (p *Peer) IsOnline(timeout time.Duration) bool {
	if p.MissedChecks >= MaxMissedChecks {
		return false
	}
	return time.Since(p.LastSeen) < timeout
}

// String returns a human-readable summary of the peer.
func (p *Peer) String() string {
	return fmt.Sprintf("Peer{%s @ %s, model=%s, ctx=%d, tps=%.1f, load=%.2f, missed=%d}",
		p.NodeID, p.Address, p.Model, p.ContextWindow, p.ThroughputTPS, p.Load, p.MissedChecks)
}

// ============================================================================
// INTERFACES
// ============================================================================

// PeerRegistry is the interface for peer discovery and selection.
// Components depend on this interface rather than a concrete implementation,
// enabling independent testing of the registry, forwarder, health checker,
// and router hook.
type PeerRegistry interface {
	// Register adds or updates a peer in the registry.
	Register(peer *Peer)

	// Remove removes a peer by NodeID.
	Remove(nodeID string)

	// Get returns a peer by NodeID, or nil if not found.
	Get(nodeID string) *Peer

	// List returns all known peers (snapshot).
	List() []*Peer

	// Count returns the number of registered peers.
	Count() int

	// GetCapable returns online peers meeting the minimum context and
	// classification requirements.
	GetCapable(minContext int, classification string) []*Peer

	// SelectBest picks the best peer for a query with the given complexity
	// hint and classification. Returns nil if no suitable peer exists.
	SelectBest(complexity string, classification string) *Peer

	// IncrementMissed increments the missed-check counter for a peer.
	// Returns the new counter value.
	IncrementMissed(nodeID string) int

	// ResetMissed resets the missed-check counter for a peer (on successful check).
	ResetMissed(nodeID string)
}

// ============================================================================
// MESH CONFIGURATION
// ============================================================================

// MeshConfig holds configuration for the mesh network layer.
type MeshConfig struct {
	// NodeID is this node's unique identifier.
	NodeID string

	// ListenPort is the port this node listens on for mesh traffic.
	ListenPort int

	// AdvertiseInterval is how often to broadcast mDNS advertisements.
	AdvertiseInterval time.Duration

	// HealthCheckInterval is how often to ping each peer.
	HealthCheckInterval time.Duration

	// PeerTimeout is how long before an unseen peer is considered dead.
	PeerTimeout time.Duration

	// Model is the model name to advertise.
	Model string

	// Quantization is the quantization scheme to advertise.
	Quantization string

	// ContextWindow is the context window size to advertise.
	ContextWindow int

	// ThroughputTPS is the throughput to advertise.
	ThroughputTPS float64

	// Classification is the data classification to advertise.
	Classification string

	// Languages is the set of ISO 639-1 codes this node advertises
	// to peers. Operators set this in node-config to declare which
	// language-specialized models the node hosts (e.g. ["en", "tl"]).
	Languages []string

	// ForwardTimeoutSec is the maximum seconds to wait for a peer to start
	// streaming back a response. Defaults to 30.
	ForwardTimeoutSec int

	// InviteSecret is the shared mesh HMAC secret used to mint and verify
	// invite tokens for /mesh/peers POST. Must be at least 32 bytes when
	// set. When unset, /mesh/peers POST runs in legacy mode (open-add)
	// for backwards compatibility with pre-v1.0 deploys; Mycelium v1.0
	// deploys MUST set this for production use.
	InviteSecret []byte

	// MeshID identifies this mesh for invite-token audience checks. When
	// empty, falls back to NodeID. Audience-bound invites prevent a token
	// minted for mesh-A from being accepted by mesh-B.
	MeshID string

	// TLSCertPath is the on-disk path to a PEM-encoded server cert. When
	// set together with TLSKeyPath, the mesh listener serves TLS using
	// this cert. When empty, the mesh listener falls back to plaintext
	// HTTP (legacy / lab posture). Mycelium v1.0 production deploys MUST
	// set both paths; the binary auto-generates a self-signed cert on
	// first start when the files do not exist.
	TLSCertPath string

	// TLSKeyPath is the on-disk path to the PEM-encoded private key
	// matching TLSCertPath. See TLSCertPath for the full contract.
	TLSKeyPath string

	// Tactical enables DDIL posture: skip mDNS, DHT, NAT discovery, and
	// any other phone-home behavior. Peers must be loaded via ApplyManifest.
	// Required for SOF tactical deploys in contested EM environments.
	Tactical bool

	// DisableMDNS skips mDNS advertisement and listener at start.
	// Implied by Tactical=true; can be set independently for non-SOF
	// privacy-conscious deploys.
	DisableMDNS bool

	// DisableDHT skips Kademlia DHT bootstrap. Implied by Tactical=true.
	DisableDHT bool

	// DisableNAT skips STUN/UPnP NAT discovery. Implied by Tactical=true.
	DisableNAT bool

	// VolatileKeys causes the TLS cert and key to be generated in memory
	// at every start (never persisted to disk). The cert fingerprint
	// changes on every restart. Required for SOF tactical posture: a
	// captured device's disk yields nothing useful about the team mesh.
	// When VolatileKeys=true, TLSCertPath and TLSKeyPath are ignored.
	VolatileKeys bool

	// DeadManTimeout enables the dead-man switch. After this duration
	// of no operator activity (no inbound chat, no peer add, no
	// dashboard hit), the configured DeadManAction fires. Zero
	// disables the watcher (default; opt-in via tactical bundle).
	DeadManTimeout time.Duration

	// DeadManAction selects what fires on dead-man expiry. Defaults
	// to DeadManZeroize (in-memory wipe + on-disk wipe via the host's
	// zeroize callback). DeadManStop just halts services, leaves disk.
	DeadManAction DeadManAction

	// DeadManFire is the callback invoked when the dead-man timer
	// expires. Wired by the host (cmd/mesh-node) to invoke the
	// zeroize CLI or stop the systemd unit.
	DeadManFire func(action DeadManAction)

	// TAK enables the TAK / ATAK CoT bridge. When ServerAddr is set,
	// chat completion responses (opt-in per request OR default-on
	// per node) emit a CoT marker to the team's TAK server. Operators
	// see AI answers on their existing ATAK COP.
	TAK TAKConfig

	// MissionKBDir is the path to the operator's drop-folder for
	// mission knowledge base documents (~/.mycelium/mission-kb/ by
	// convention). When set, queries with the ":rag" model suffix
	// auto-augment with top-K matching chunks from the folder.
	MissionKBDir string

	// MissionKBEmbed is the EmbedFunc used to embed both ingested
	// documents and incoming queries. Wired by the host (cmd/mesh-node)
	// to NewBackendEmbedder against the configured local backend.
	// Empty/nil disables the KB cleanly.
	MissionKBEmbed EmbedFunc

	// MoE configures the distributed Mixture-of-Experts coordinator
	// (Thornveil proprietary). When NumLayers + ExpertsPerLayer + TopK +
	// HiddenDim are all positive, Mesh.New constructs a Coordinator
	// from the existing ExpertProxy + ExpertRegistry. Operators opt
	// in per-request via model suffix ":moe". Default zero values
	// disable the coordinator cleanly.
	MoE CoordinatorConfig
}

// DefaultConfig returns a MeshConfig with sensible defaults.
func DefaultConfig(nodeID string) MeshConfig {
	return MeshConfig{
		NodeID:              nodeID,
		ListenPort:          8787,
		AdvertiseInterval:   10 * time.Second,
		HealthCheckInterval: 30 * time.Second,
		PeerTimeout:         90 * time.Second,
		Classification:      "UNCLASS",
		ForwardTimeoutSec:   30,
	}
}

// Validate checks the configuration for required fields and sane values.
func (c *MeshConfig) Validate() error {
	if c.NodeID == "" {
		return fmt.Errorf("mesh: NodeID is required")
	}
	if c.ListenPort <= 0 || c.ListenPort > 65535 {
		return fmt.Errorf("mesh: ListenPort must be between 1 and 65535, got %d", c.ListenPort)
	}
	if c.AdvertiseInterval <= 0 {
		return fmt.Errorf("mesh: AdvertiseInterval must be positive")
	}
	if c.HealthCheckInterval <= 0 {
		return fmt.Errorf("mesh: HealthCheckInterval must be positive")
	}
	if c.PeerTimeout <= c.HealthCheckInterval {
		return fmt.Errorf("mesh: PeerTimeout (%v) must be greater than HealthCheckInterval (%v)",
			c.PeerTimeout, c.HealthCheckInterval)
	}
	return nil
}

// ============================================================================
// MESH MANAGER
// ============================================================================

// Mesh is the top-level coordinator for the mesh network layer.
// It owns the discovery service, peer registry, query forwarder, health
// checker, expert registry, proof-of-inference, style normalizer, NAT
// traversal, and the invite-token signer that gates /mesh/peers POST.
type Mesh struct {
	config    MeshConfig
	registry  *Registry
	discovery *Discovery
	forwarder *Forwarder
	health    *HealthChecker
	hook      *RouterHook
	experts   *ExpertRegistry
	proxy     *ExpertProxy
	poi       *ProofOfInference
	style     *StyleNormalizer
	nat       *NATTraversal
	invites   *InviteSigner // nil when InviteSecret is not configured
	pins      *PinStore     // peer cert fingerprint pin store (TOFU)
	tlsCert   *tls.Certificate
	deadman   *DeadMan     // nil when DeadManTimeout <= 0
	tak       *TAKBridge   // nil when TAK.ServerAddr is empty
	missionKB *MissionKB   // nil when MissionKBDir is empty
	moe       *Coordinator // nil when MoE.NumLayers <= 0
	logger    *slog.Logger
	cancel    context.CancelFunc

	// B-phase observable-convergence substrate. Optional: when crdt/graph are
	// non-nil the convergence snapshot uses true CRDT version-vector energy and
	// Menger vertex-disjoint connectivity instead of the v1 membership/health
	// approximation. Set via AttachConvergence.
	crdt  *CRDTStore
	graph *PeerGraph
	// graphMu guards the graph POINTER (not its contents). The graph is swapped
	// wholesale (to a freshly-built, thereafter-immutable PeerGraph) by the
	// topology-sync loop, so readers capture the pointer once under RLock and the
	// graph they hold never mutates underneath them — race-free.
	graphMu sync.RWMutex

	// Attestation layer (C-phase): trust keyring (peer pubkeys + trust domains)
	// and the verified-holder index. When attached, the resolver verifies holder
	// claims and reach-back reports trust-diverse path counts. Set via
	// AttachAttestation.
	keyring  *TrustKeyring
	attIndex *AttestationIndex
	// equivDetector catches Byzantine authors that equivocate (sign two
	// contradictory Blocklace blocks at the same chain position). Created by
	// AttachAttestation; ReceiveBlock observes blocks through it and revokes any
	// detected equivocator. (Blocklace, #301)
	equivDetector *EquivocationDetector
}

// AttachConvergence wires the B-phase CRDT store and peer-edge graph into the
// mesh so ConvergenceSnapshot reports true (CRDT) divergence energy and
// Menger-provable connectivity. Safe to call once after New. Passing nil for
// either leaves the v1 approximation in place for that dimension.
func (m *Mesh) AttachConvergence(store *CRDTStore, graph *PeerGraph) {
	m.crdt = store
	m.setGraph(graph)
}

// setGraph atomically swaps the topology graph pointer.
func (m *Mesh) setGraph(g *PeerGraph) {
	m.graphMu.Lock()
	m.graph = g
	m.graphMu.Unlock()
}

// currentGraph returns the current topology graph pointer under RLock. Callers
// capture it once and use the returned (immutable) graph for the rest of their
// computation, so a concurrent swap never tears a read.
func (m *Mesh) currentGraph() *PeerGraph {
	m.graphMu.RLock()
	defer m.graphMu.RUnlock()
	return m.graph
}

// AttachAttestation wires the C-phase trust keyring and verified-holder index so
// the resolver verifies holder claims (verify-on-fetch) and reach-back reports
// trust-diverse path counts. Safe to call once after New.
func (m *Mesh) AttachAttestation(kr *TrustKeyring, ix *AttestationIndex) {
	m.keyring = kr
	m.attIndex = ix
	if kr != nil {
		m.equivDetector = NewEquivocationDetector()
	}
}

// ReceiveBlock is the Blocklace ingest path: verify a block's signature, check it
// for equivocation against the author's chain, and — if accepted — merge its CRDT
// payload. A detected equivocation REVOKES the author's key (excluding it from all
// future verification) and returns the self-proving fraud certificate. Returns
// (proof, true) on equivocation; (zero, false) otherwise. An invalid signature
// returns an error without blaming the author for others' forgeries.
func (m *Mesh) ReceiveBlock(b SignedBlock) (EquivocationProof, bool, error) {
	if m.keyring == nil || m.equivDetector == nil {
		return EquivocationProof{}, false, fmt.Errorf("mesh: attestation/blocklace not attached")
	}
	if err := VerifyBlock(m.keyring, b); err != nil {
		return EquivocationProof{}, false, err
	}
	if proof, bad := m.equivDetector.Observe(b); bad {
		// Self-proving fraud: exclude the equivocator from the mesh.
		m.keyring.Revoke(b.Author)
		if m.attIndex != nil {
			m.attIndex.Forget(b.Author)
		}
		m.logger.Warn("equivocation detected — author revoked",
			"author", b.Author, "seq", b.Seq)
		return proof, true, nil
	}
	if m.crdt != nil {
		m.crdt.MergeRemote(b.CRDTObject())
	}
	return EquivocationProof{}, false, nil
}

// EquivocationDetector returns the attached detector (nil if not attached).
func (m *Mesh) EquivocationDetector() *EquivocationDetector { return m.equivDetector }

// Keyring returns the attached trust keyring (nil if not attached).
func (m *Mesh) Keyring() *TrustKeyring { return m.keyring }

// Attestations returns the attached verified-holder index (nil if not attached).
func (m *Mesh) Attestations() *AttestationIndex { return m.attIndex }

// CRDT returns the attached CRDT store (nil if not attached).
func (m *Mesh) CRDT() *CRDTStore { return m.crdt }

// Graph returns the attached peer-edge graph (nil if not attached).
func (m *Mesh) Graph() *PeerGraph { return m.currentGraph() }

// New creates and starts a new Mesh instance. Discovery, health checking, and
// peer expiry all begin immediately. The provided context controls the lifetime
// of all background goroutines. Call Stop to shut down gracefully.
func New(ctx context.Context, cfg MeshConfig, logger *slog.Logger) (*Mesh, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if logger == nil {
		logger = slog.Default()
	}
	logger = logger.With("component", "mesh", "node_id", cfg.NodeID)

	ctx, cancel := context.WithCancel(ctx)

	registry := NewRegistry(cfg.PeerTimeout, logger)
	pins := NewPinStore()
	forwarder := NewForwarderWithPins(logger, cfg.ForwardTimeoutSec, pins)
	disc := NewDiscovery(ctx, cfg, registry, logger)
	hc := NewHealthChecker(ctx, cfg, registry, logger)
	hook := NewRouterHook(registry, forwarder, cfg, logger)

	// Distributed MoE expert registry and computation proxy.
	experts := NewExpertRegistry(logger)
	proxy := NewExpertProxy(experts, logger)

	// 3-layer Proof-of-Inference verification system.
	poi := NewProofOfInference(0.01)

	// Cross-model style normalization.
	style := NewStyleNormalizer(DefaultMeshStyle)

	// NAT traversal for WAN connectivity.
	nat := NewNATTraversal(cfg.ListenPort, logger)

	// Invite-token signer; required for tactical-grade /mesh/peers POST.
	// When InviteSecret is unset, the signer is nil and the API handler
	// runs in open-add (legacy) mode. This keeps the lab/dev workflow
	// usable while still letting production set a secret for safety.
	var invites *InviteSigner
	if len(cfg.InviteSecret) > 0 {
		audience := cfg.MeshID
		if audience == "" {
			audience = cfg.NodeID
		}
		var err error
		invites, err = NewInviteSigner(InviteSignerOptions{
			Secret: cfg.InviteSecret,
			MeshID: audience,
		})
		if err != nil {
			cancel()
			return nil, fmt.Errorf("mesh: invite signer init: %w", err)
		}
	}

	// TLS cert resolution:
	//   - VolatileKeys=true: generate fresh in-memory each start, never
	//     touch disk. Cert fingerprint changes per process lifetime.
	//   - TLSCertPath + TLSKeyPath set: load-or-generate, persisted.
	//   - Neither set: TLS disabled (legacy / dev posture).
	var tlsCert *tls.Certificate
	switch {
	case cfg.VolatileKeys:
		c, err := GenerateSelfSignedCert(cfg.NodeID)
		if err != nil {
			cancel()
			return nil, fmt.Errorf("mesh: volatile tls cert: %w", err)
		}
		tlsCert = c
		logger.Info("tls cert generated in volatile (memory-only) mode",
			"reason", "VolatileKeys=true; cert will not survive process restart")
	case cfg.TLSCertPath != "" && cfg.TLSKeyPath != "":
		c, err := LoadOrGenerateCert(cfg.TLSCertPath, cfg.TLSKeyPath, cfg.NodeID)
		if err != nil {
			cancel()
			return nil, fmt.Errorf("mesh: tls cert: %w", err)
		}
		tlsCert = c
	}

	// Dead-man switch (opt-in via tactical bundle).
	deadman := NewDeadMan(DeadManConfig{
		Timeout: cfg.DeadManTimeout,
		Action:  cfg.DeadManAction,
		OnFire:  cfg.DeadManFire,
	}, logger)

	// TAK / ATAK CoT bridge (opt-in via TAK.ServerAddr).
	takBridge := NewTAKBridge(cfg.TAK)

	// Mission knowledge base (opt-in via MissionKBDir).
	missionKB := NewMissionKB(cfg.MissionKBDir, cfg.MissionKBEmbed)

	// Distributed MoE coordinator (opt-in via MoE.NumLayers > 0).
	// Reuses the existing expert registry + proxy; the core mechanism
	// is the orchestration logic in coordinator.go.
	var moe *Coordinator
	if cfg.MoE.NumLayers > 0 && cfg.MoE.ExpertsPerLayer > 0 && cfg.MoE.TopK > 0 && cfg.MoE.HiddenDim > 0 {
		c, mErr := NewCoordinator(cfg.MoE, proxy, experts, logger)
		if mErr != nil {
			cancel()
			return nil, fmt.Errorf("mesh: moe coordinator: %w", mErr)
		}
		moe = c
	}

	m := &Mesh{
		config:    cfg,
		registry:  registry,
		discovery: disc,
		forwarder: forwarder,
		health:    hc,
		hook:      hook,
		experts:   experts,
		proxy:     proxy,
		poi:       poi,
		style:     style,
		nat:       nat,
		invites:   invites,
		pins:      pins,
		tlsCert:   tlsCert,
		deadman:   deadman,
		tak:       takBridge,
		missionKB: missionKB,
		moe:       moe,
		logger:    logger,
		cancel:    cancel,
	}
	// Best-effort initial ingest of the mission KB. Done in a
	// background goroutine so a slow embedder does not block start.
	if missionKB != nil {
		go func() {
			ingestCtx, cancelIngest := context.WithTimeout(ctx, 5*time.Minute)
			defer cancelIngest()
			n, err := missionKB.IngestDir(ingestCtx)
			if err != nil {
				logger.Warn("mission KB initial ingest failed", "err", err)
			} else {
				logger.Info("mission KB ingested", "chunks", n, "dir", missionKB.Dir())
			}
		}()
	}
	if deadman != nil {
		deadman.Start(ctx)
	}

	// Tactical mode is the union of all phone-home disables. We honor
	// individual flags too so non-SOF deploys can opt out of mDNS alone
	// without taking the full tactical-posture lockdown.
	skipMDNS := cfg.Tactical || cfg.DisableMDNS
	skipNAT := cfg.Tactical || cfg.DisableNAT
	// DHT skip honored by future Phase B work; v1.0 mesh has no DHT
	// bootstrap call yet, but the flag is recorded for forward-compat.
	_ = cfg.Tactical || cfg.DisableDHT

	// Start background services.
	hc.Start()
	if !skipMDNS {
		disc.Start()
	} else {
		logger.Info("mDNS discovery disabled (tactical posture or explicit opt-out)")
	}

	// Discover NAT configuration for WAN mesh (non-blocking).
	if !skipNAT {
		go func() {
			natCtx, natCancel := context.WithTimeout(ctx, 10*time.Second)
			defer natCancel()
			info, err := nat.Discover(natCtx)
			if err != nil {
				logger.Warn("NAT discovery failed, LAN-only mode", "err", err)
			} else {
				logger.Info("NAT discovered", "public_addr", info.PublicIP+":"+fmt.Sprintf("%d", info.PublicPort), "method", info.Method)
			}
		}()
	} else {
		logger.Info("NAT discovery disabled (tactical posture or explicit opt-out)")
	}

	logger.Info("mesh started",
		"listen_port", cfg.ListenPort,
		"advertise_interval", cfg.AdvertiseInterval,
		"health_interval", cfg.HealthCheckInterval,
		"peer_timeout", cfg.PeerTimeout,
	)

	return m, nil
}

// Stop shuts down all mesh background services gracefully. In tactical
// posture, also wipes the in-memory invite secret so a memory dump
// captured AFTER stop reveals nothing useful. Live-process memory dump
// while running is out of scope (v1.1: hardware-backed key storage).
func (m *Mesh) Stop() {
	m.logger.Info("mesh stopping")
	m.cancel() // signals all background goroutines
	m.health.Stop()
	m.discovery.Stop()
	m.registry.Close()
	if m.nat != nil {
		m.nat.Close()
	}
	if m.deadman != nil {
		m.deadman.Stop()
	}
	if m.tak != nil {
		_ = m.tak.Close()
	}
	if m.config.Tactical && m.invites != nil {
		m.invites.ZeroizeSecret()
		m.logger.Info("tactical: invite secret zeroized in-memory on stop")
	}
	m.logger.Info("mesh stopped")
}

// Experts returns the distributed MoE expert registry.
func (m *Mesh) Experts() *ExpertRegistry { return m.experts }

// ExpertProxy returns the expert computation proxy with prefetching.
func (m *Mesh) ExpertProxy() *ExpertProxy { return m.proxy }

// PoI returns the Proof-of-Inference verification system.
func (m *Mesh) PoI() *ProofOfInference { return m.poi }

// StyleNorm returns the cross-model style normalizer.
func (m *Mesh) StyleNorm() *StyleNormalizer { return m.style }

// NAT returns the NAT traversal coordinator.
func (m *Mesh) NAT() *NATTraversal { return m.nat }

// Invites returns the invite-token signer/verifier, or nil when this
// mesh runs in legacy open-add mode (no shared secret configured).
func (m *Mesh) Invites() *InviteSigner { return m.invites }

// Pins returns the peer cert fingerprint pin store. Always non-nil; an
// empty store means TOFU mode is in effect.
func (m *Mesh) Pins() *PinStore { return m.pins }

// TLSCert returns the configured server TLS cert, or nil when the mesh
// is running plaintext (no TLSCertPath configured). Callers wrap their
// listener with this cert via mesh.MeshServerTLSConfig.
func (m *Mesh) TLSCert() *tls.Certificate { return m.tlsCert }

// DeadMan returns the dead-man switch watcher, or nil when not
// configured. Callers Touch() it from operator-activity sources.
func (m *Mesh) DeadMan() *DeadMan { return m.deadman }

// TAK returns the TAK / ATAK CoT bridge, or nil when no TAK server
// is configured. Callers (chat handler) emit answers via
// bridge.EmitAnswer.
func (m *Mesh) TAK() *TAKBridge { return m.tak }

// MissionKB returns the mission knowledge base, or nil when no drop
// folder is configured. Callers Search() it on opt-in queries.
func (m *Mesh) MissionKB() *MissionKB { return m.missionKB }

// MoE returns the distributed Mixture-of-Experts coordinator, or nil
// when not configured. The chat handler routes ":moe"-suffixed
// requests through coordinator.Generate.
func (m *Mesh) MoE() *Coordinator { return m.moe }

// Registry returns the peer registry.
func (m *Mesh) Registry() *Registry {
	return m.registry
}

// Forwarder returns the query forwarder.
func (m *Mesh) Forwarder() *Forwarder {
	return m.forwarder
}

// Hook returns the router integration hook for Stage 8 mesh routing.
func (m *Mesh) Hook() *RouterHook {
	return m.hook
}

// Config returns the mesh configuration.
func (m *Mesh) Config() MeshConfig {
	return m.config
}

// RegisterRoutes attaches the mesh management HTTP endpoints to the given mux.
// Delegates to the API layer defined in api.go.
func (m *Mesh) RegisterRoutes(mux *http.ServeMux) {
	registerMeshAPI(m, mux)
}
