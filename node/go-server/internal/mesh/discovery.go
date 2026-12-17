// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package mesh

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ============================================================================
// MDNS CONSTANTS
// ============================================================================

const (
	// mdnsService is the mDNS service type for Mycelium nodes.
	mdnsService = "_mycelium._tcp"

	// mdnsDomain is the mDNS browsing domain.
	mdnsDomain = "local."

	// mdnsMulticastAddr is the standard mDNS multicast address.
	mdnsMulticastAddr = "224.0.0.251:5353"

	// maxUDPPayload is the maximum size of a UDP mDNS packet.
	maxUDPPayload = 9000
)

// ============================================================================
// DISCOVERY
// ============================================================================

// Discovery handles mDNS-based node advertisement and peer listener.
// It periodically broadcasts this node's capabilities on the local network
// and listens for advertisements from other Mycelium nodes.
//
// The advertisement format uses a simple text protocol over UDP multicast.
// Each node broadcasts key=value TXT records under the _mycelium._tcp.local.
// service name. If the hashicorp/mdns library is available, it can be used
// as a drop-in replacement; the current implementation uses raw multicast
// for zero external dependencies during prototyping.
type Discovery struct {
	config   MeshConfig
	registry PeerRegistry
	logger   *slog.Logger
	ctx      context.Context

	// conn is the shared UDP multicast connection for send/receive.
	conn *net.UDPConn

	stopCh chan struct{}
	wg     sync.WaitGroup
}

// NewDiscovery creates a new Discovery service. Call Start to begin
// broadcasting and listening.
func NewDiscovery(ctx context.Context, cfg MeshConfig, registry PeerRegistry, logger *slog.Logger) *Discovery {
	return &Discovery{
		config:   cfg,
		registry: registry,
		logger:   logger.With("subsystem", "discovery"),
		ctx:      ctx,
		stopCh:   make(chan struct{}),
	}
}

// Start begins the mDNS advertisement broadcaster and listener.
// Both run as background goroutines until Stop is called or the parent
// context is cancelled.
func (d *Discovery) Start() {
	conn, err := d.openMulticastConn()
	if err != nil {
		d.logger.Warn("mDNS init failed, falling back to manual peer addition only",
			"error", err)
		return
	}
	d.conn = conn

	d.wg.Add(2)
	go d.advertiseLoop()
	go d.listenLoop()

	d.logger.Info("mDNS started",
		"service", mdnsService,
		"advertise_interval", d.config.AdvertiseInterval,
	)
}

// Stop shuts down the advertisement broadcaster and listener.
func (d *Discovery) Stop() {
	close(d.stopCh)
	if d.conn != nil {
		// Closing the connection unblocks the listener ReadFromUDP call.
		d.conn.Close()
	}
	d.wg.Wait()
	d.logger.Info("mDNS stopped")
}

// AddPeer manually registers a peer by its address. This is the fallback
// when mDNS is unavailable (e.g. cross-subnet, cloud nodes). The health
// checker will fill in capabilities on its next pass.
func (d *Discovery) AddPeer(address string) error {
	if address == "" {
		return fmt.Errorf("mesh/discovery: address is required")
	}

	peer := &Peer{
		NodeID:   "pending-" + address,
		Address:  address,
		LastSeen: time.Now(),
	}

	d.registry.Register(peer)
	d.logger.Info("manual peer added", "address", address)
	return nil
}

// ============================================================================
// ADVERTISEMENT
// ============================================================================

// advertiseLoop periodically broadcasts this node's capabilities via mDNS.
func (d *Discovery) advertiseLoop() {
	defer d.wg.Done()

	ticker := time.NewTicker(d.config.AdvertiseInterval)
	defer ticker.Stop()

	// Broadcast immediately on start, then on each tick.
	d.broadcast()

	for {
		select {
		case <-d.ctx.Done():
			return
		case <-d.stopCh:
			return
		case <-ticker.C:
			d.broadcast()
		}
	}
}

// broadcast sends a single mDNS advertisement packet containing this node's
// capabilities as TXT records.
func (d *Discovery) broadcast() {
	payload := d.buildAdvertisement()

	addr, err := net.ResolveUDPAddr("udp4", mdnsMulticastAddr)
	if err != nil {
		d.logger.Error("mDNS resolve failed", "error", err)
		return
	}

	if _, err = d.conn.WriteToUDP(payload, addr); err != nil {
		d.logger.Error("mDNS broadcast failed", "error", err)
		return
	}
}

// buildAdvertisement creates the mDNS TXT record payload.
// Format: key=value pairs separated by newlines, prefixed with the service name.
//
// Example:
//
//	_mycelium._tcp.local.
//	node_id=abc-123
//	address=:8787
//	model=Qwen3.5-122B-A10B
//	quantization=GPTQ-Int4
//	context=250000
//	tps=105.0
//	classification=CUI
func (d *Discovery) buildAdvertisement() []byte {
	lines := []string{
		mdnsService + "." + mdnsDomain,
		"node_id=" + d.config.NodeID,
		fmt.Sprintf("address=:%d", d.config.ListenPort),
		"model=" + d.config.Model,
		"quantization=" + d.config.Quantization,
		fmt.Sprintf("context=%d", d.config.ContextWindow),
		fmt.Sprintf("tps=%.1f", d.config.ThroughputTPS),
		"classification=" + d.config.Classification,
	}
	return []byte(strings.Join(lines, "\n"))
}

// ============================================================================
// LISTENER
// ============================================================================

// listenLoop reads incoming mDNS advertisements and registers discovered peers.
func (d *Discovery) listenLoop() {
	defer d.wg.Done()

	buf := make([]byte, maxUDPPayload)

	for {
		select {
		case <-d.ctx.Done():
			return
		case <-d.stopCh:
			return
		default:
		}

		// Set a read deadline so we periodically check the stop channel.
		d.conn.SetReadDeadline(time.Now().Add(2 * time.Second))

		n, remoteAddr, err := d.conn.ReadFromUDP(buf)
		if err != nil {
			// Timeout is expected; check stop channel and loop.
			if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
				continue
			}
			// If connection is closed, we're shutting down.
			select {
			case <-d.stopCh:
				return
			case <-d.ctx.Done():
				return
			default:
				d.logger.Warn("mDNS read error", "error", err)
				continue
			}
		}

		d.handleAdvertisement(buf[:n], remoteAddr)
	}
}

// handleAdvertisement parses an incoming mDNS advertisement and registers
// the peer if it is a valid Mycelium node (and not ourselves).
func (d *Discovery) handleAdvertisement(data []byte, remoteAddr *net.UDPAddr) {
	payload := string(data)
	lines := strings.Split(payload, "\n")

	expectedService := mdnsService + "." + mdnsDomain
	if len(lines) < 2 || lines[0] != expectedService {
		return // Not a Mycelium advertisement.
	}

	// Parse TXT record fields.
	fields := make(map[string]string)
	for _, line := range lines[1:] {
		parts := strings.SplitN(line, "=", 2)
		if len(parts) == 2 {
			fields[parts[0]] = parts[1]
		}
	}

	nodeID := fields["node_id"]
	if nodeID == "" || nodeID == d.config.NodeID {
		return // Ignore our own advertisements.
	}

	// Resolve the peer's address. The advertisement contains ":port", so we
	// prepend the remote IP.
	address := fields["address"]
	if strings.HasPrefix(address, ":") {
		address = remoteAddr.IP.String() + address
	}

	contextWindow, _ := strconv.Atoi(fields["context"])
	tps, _ := strconv.ParseFloat(fields["tps"], 64)

	peer := &Peer{
		NodeID:         nodeID,
		Address:        address,
		Model:          fields["model"],
		Quantization:   fields["quantization"],
		ContextWindow:  contextWindow,
		ThroughputTPS:  tps,
		Classification: fields["classification"],
		LastSeen:       time.Now(),
		Reputation:     0.5, // Start at neutral reputation.
	}

	d.registry.Register(peer)
	d.logger.Info("peer discovered",
		"peer_node_id", peer.NodeID,
		"address", peer.Address,
		"model", peer.Model,
		"context", peer.ContextWindow,
		"tps", peer.ThroughputTPS,
		"classification", peer.Classification,
	)
}

// ============================================================================
// NETWORK HELPERS
// ============================================================================

// openMulticastConn opens a UDP connection for mDNS multicast send/receive.
func (d *Discovery) openMulticastConn() (*net.UDPConn, error) {
	addr, err := net.ResolveUDPAddr("udp4", mdnsMulticastAddr)
	if err != nil {
		return nil, fmt.Errorf("mesh/discovery: resolve multicast addr: %w", err)
	}

	conn, err := net.ListenMulticastUDP("udp4", nil, addr)
	if err != nil {
		return nil, fmt.Errorf("mesh/discovery: listen multicast: %w", err)
	}

	return conn, nil
}
