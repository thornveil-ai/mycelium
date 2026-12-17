// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package mesh

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"sync"
	"time"
)

// ============================================================================
// KADEMLIA DHT — WIDE-AREA NODE DISCOVERY
// ============================================================================
//
// This implements a Kademlia-inspired DHT for discovering Mycelium nodes
// across subnets and WANs where mDNS multicast cannot reach. Each node has
// a 160-bit identifier derived from SHA-1 of its NodeID string. Distance
// between nodes is computed via XOR of their identifiers.
//
// Key concepts:
//   - NodeID: 160-bit identifier (20 bytes), stored as [20]byte
//   - XOR distance: bitwise XOR of two NodeIDs defines closeness
//   - k-buckets: 160 buckets (one per bit), each holding up to k=20 peers
//   - RPCs: PING, FIND_NODE, FIND_VALUE, STORE
//   - Alpha: concurrency factor for iterative lookups (alpha=3)
//
// The DHT integrates with the existing PeerRegistry: discovered nodes are
// automatically registered so the load balancer and router can use them.

// ============================================================================
// CONSTANTS
// ============================================================================

const (
	// dhtKeySize is the size of a DHT node ID in bytes (160 bits).
	dhtKeySize = 20

	// dhtBucketCount is the number of k-buckets (one per bit of the key).
	dhtBucketCount = 160

	// dhtK is the replication parameter — max entries per k-bucket.
	dhtK = 20

	// dhtAlpha is the concurrency factor for iterative lookups.
	dhtAlpha = 3

	// dhtRefreshInterval is how often to refresh stale k-buckets.
	dhtRefreshInterval = 15 * time.Minute

	// dhtBucketStaleThreshold is how long before a bucket is considered stale
	// and eligible for refresh.
	dhtBucketStaleThreshold = 30 * time.Minute

	// dhtRPCTimeout is the maximum time to wait for a DHT RPC response.
	dhtRPCTimeout = 10 * time.Second

	// dhtIterativeLookupMax is the maximum number of iterations in an
	// iterative FIND_NODE lookup before giving up.
	dhtIterativeLookupMax = 20

	// dhtRepublishInterval is how often to re-store local key-value pairs
	// to ensure they survive node churn.
	dhtRepublishInterval = 1 * time.Hour
)

// ============================================================================
// DHT NODE ID
// ============================================================================

// DHTNodeID is a 160-bit identifier for a node in the Kademlia DHT.
type DHTNodeID [dhtKeySize]byte

// DHTNodeIDFromString derives a deterministic 160-bit ID from a string
// (typically the Mycelium NodeID UUID) using SHA-1-sized truncation of SHA-256.
func DHTNodeIDFromString(s string) DHTNodeID {
	full := sha256.Sum256([]byte(s))
	var id DHTNodeID
	copy(id[:], full[:dhtKeySize])
	return id
}

// DHTNodeIDRandom generates a random 160-bit DHT node ID.
func DHTNodeIDRandom() DHTNodeID {
	var id DHTNodeID
	if _, err := rand.Read(id[:]); err != nil {
		// Fallback: use time-based seed. This should never happen in practice.
		h := sha256.Sum256([]byte(fmt.Sprintf("%d", time.Now().UnixNano())))
		copy(id[:], h[:dhtKeySize])
	}
	return id
}

// Hex returns the hex-encoded string representation of the node ID.
func (id DHTNodeID) Hex() string {
	return hex.EncodeToString(id[:])
}

// XORDistance computes the XOR distance between two DHT node IDs.
// The result is another DHTNodeID-sized byte array representing the distance.
func (id DHTNodeID) XORDistance(other DHTNodeID) DHTNodeID {
	var dist DHTNodeID
	for i := 0; i < dhtKeySize; i++ {
		dist[i] = id[i] ^ other[i]
	}
	return dist
}

// BucketIndex returns the k-bucket index for the given target relative to
// this node. The index is the position of the highest bit in the XOR distance
// (0 = farthest, 159 = closest). Returns -1 if the IDs are identical.
func (id DHTNodeID) BucketIndex(target DHTNodeID) int {
	dist := id.XORDistance(target)
	for i := 0; i < dhtKeySize; i++ {
		if dist[i] == 0 {
			continue
		}
		// Find the highest set bit in this byte.
		b := dist[i]
		bitPos := 7
		for b >>= 1; b > 0; b >>= 1 {
			bitPos--
		}
		return (dhtBucketCount - 1) - (i*8 + (7 - bitPos))
	}
	return -1 // Identical IDs.
}

// Less returns true if id is numerically less than other (for sorting).
func (id DHTNodeID) Less(other DHTNodeID) bool {
	for i := 0; i < dhtKeySize; i++ {
		if id[i] < other[i] {
			return true
		}
		if id[i] > other[i] {
			return false
		}
	}
	return false
}

// ============================================================================
// DHT CONTACT
// ============================================================================

// DHTContact represents a node known to the DHT with its network address
// and last-seen timestamp.
type DHTContact struct {
	// ID is the 160-bit DHT identifier for this node.
	ID DHTNodeID `json:"id"`

	// NodeID is the Mycelium NodeID string (UUID).
	NodeID string `json:"node_id"`

	// Address is the reachable endpoint in "host:port" format.
	Address string `json:"address"`

	// LastSeen is the last time this contact responded to an RPC.
	LastSeen time.Time `json:"last_seen"`

	// RTTMs is the round-trip time of the last successful RPC in milliseconds.
	RTTMs int64 `json:"rtt_ms"`
}

// ============================================================================
// K-BUCKET
// ============================================================================

// kBucket is a single bucket in the Kademlia routing table. Each bucket
// stores up to dhtK contacts ordered by most-recently-seen (tail = freshest).
type kBucket struct {
	mu       sync.RWMutex
	contacts []*DHTContact
	lastSeen time.Time // when the bucket was last accessed
}

// newKBucket creates an empty k-bucket.
func newKBucket() *kBucket {
	return &kBucket{
		contacts: make([]*DHTContact, 0, dhtK),
		lastSeen: time.Now(),
	}
}

// Len returns the number of contacts in the bucket.
func (b *kBucket) Len() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.contacts)
}

// Contacts returns a snapshot of all contacts in the bucket.
func (b *kBucket) Contacts() []*DHTContact {
	b.mu.RLock()
	defer b.mu.RUnlock()
	result := make([]*DHTContact, len(b.contacts))
	copy(result, b.contacts)
	return result
}

// Update adds or refreshes a contact in the bucket. If the contact already
// exists, it is moved to the tail (most recently seen). If the bucket is
// full and the contact is new, the least-recently-seen contact is evicted
// only if it fails a ping check (returns false). If eviction is needed
// but no ping function is provided, the new contact is discarded.
//
// Returns true if the contact was added or updated successfully.
func (b *kBucket) Update(contact *DHTContact, pingFn func(*DHTContact) bool) bool {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.lastSeen = time.Now()

	// Check if the contact already exists.
	for i, c := range b.contacts {
		if c.ID == contact.ID {
			// Move to tail (most recently seen).
			b.contacts = append(b.contacts[:i], b.contacts[i+1:]...)
			contact.LastSeen = time.Now()
			b.contacts = append(b.contacts, contact)
			return true
		}
	}

	// Bucket not full: just append.
	if len(b.contacts) < dhtK {
		contact.LastSeen = time.Now()
		b.contacts = append(b.contacts, contact)
		return true
	}

	// Bucket full: try to evict the least-recently-seen (head).
	if pingFn != nil && !pingFn(b.contacts[0]) {
		// Head is dead — evict and add new contact at tail.
		b.contacts = b.contacts[1:]
		contact.LastSeen = time.Now()
		b.contacts = append(b.contacts, contact)
		return true
	}

	// Head is alive — discard the new contact (Kademlia prefers old contacts).
	return false
}

// Remove removes a contact by ID. Returns true if it was found and removed.
func (b *kBucket) Remove(id DHTNodeID) bool {
	b.mu.Lock()
	defer b.mu.Unlock()

	for i, c := range b.contacts {
		if c.ID == id {
			b.contacts = append(b.contacts[:i], b.contacts[i+1:]...)
			return true
		}
	}
	return false
}

// IsStale returns true if the bucket has not been accessed within the
// stale threshold.
func (b *kBucket) IsStale() bool {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return time.Since(b.lastSeen) > dhtBucketStaleThreshold
}

// ============================================================================
// DHT ROUTING TABLE
// ============================================================================

// DHTRoutingTable is the Kademlia routing table consisting of 160 k-buckets.
type DHTRoutingTable struct {
	localID DHTNodeID
	buckets [dhtBucketCount]*kBucket
}

// NewDHTRoutingTable creates a new routing table for the given local node ID.
func NewDHTRoutingTable(localID DHTNodeID) *DHTRoutingTable {
	rt := &DHTRoutingTable{localID: localID}
	for i := 0; i < dhtBucketCount; i++ {
		rt.buckets[i] = newKBucket()
	}
	return rt
}

// Update adds or refreshes a contact in the appropriate k-bucket.
func (rt *DHTRoutingTable) Update(contact *DHTContact, pingFn func(*DHTContact) bool) bool {
	idx := rt.localID.BucketIndex(contact.ID)
	if idx < 0 {
		return false // Same ID as local node.
	}
	return rt.buckets[idx].Update(contact, pingFn)
}

// Remove removes a contact from the routing table.
func (rt *DHTRoutingTable) Remove(id DHTNodeID) {
	idx := rt.localID.BucketIndex(id)
	if idx >= 0 {
		rt.buckets[idx].Remove(id)
	}
}

// FindClosest returns the k closest contacts to the target ID, sorted by
// XOR distance (ascending).
func (rt *DHTRoutingTable) FindClosest(target DHTNodeID, count int) []*DHTContact {
	if count <= 0 {
		count = dhtK
	}

	// Gather all contacts from all buckets.
	var all []*DHTContact
	for i := 0; i < dhtBucketCount; i++ {
		all = append(all, rt.buckets[i].Contacts()...)
	}

	// Sort by XOR distance to the target.
	sort.Slice(all, func(i, j int) bool {
		distI := target.XORDistance(all[i].ID)
		distJ := target.XORDistance(all[j].ID)
		return distI.Less(distJ)
	})

	if len(all) > count {
		all = all[:count]
	}
	return all
}

// TotalContacts returns the total number of contacts across all buckets.
func (rt *DHTRoutingTable) TotalContacts() int {
	total := 0
	for i := 0; i < dhtBucketCount; i++ {
		total += rt.buckets[i].Len()
	}
	return total
}

// StaleBuckets returns the indices of buckets that have not been accessed
// within the stale threshold.
func (rt *DHTRoutingTable) StaleBuckets() []int {
	var stale []int
	for i := 0; i < dhtBucketCount; i++ {
		if rt.buckets[i].IsStale() && rt.buckets[i].Len() > 0 {
			stale = append(stale, i)
		}
	}
	return stale
}

// ============================================================================
// DHT RPC TYPES
// ============================================================================

// DHTRPCType identifies the type of DHT remote procedure call.
type DHTRPCType string

const (
	// DHTRPCPing checks if a node is alive.
	DHTRPCPing DHTRPCType = "PING"

	// DHTRPCFindNode requests the k closest contacts to a target ID.
	DHTRPCFindNode DHTRPCType = "FIND_NODE"

	// DHTRPCFindValue requests a stored value by key, falling back to
	// closest contacts if the value is not found locally.
	DHTRPCFindValue DHTRPCType = "FIND_VALUE"

	// DHTRPCStore requests that the receiver store a key-value pair.
	DHTRPCStore DHTRPCType = "STORE"
)

// DHTRequest is the wire format for an outbound DHT RPC.
type DHTRequest struct {
	Type    DHTRPCType `json:"type"`
	Sender  DHTContact `json:"sender"`
	Target  string     `json:"target,omitempty"`   // Hex-encoded target ID (FIND_NODE, FIND_VALUE)
	Key     string     `json:"key,omitempty"`       // Key for STORE/FIND_VALUE
	Value   string     `json:"value,omitempty"`     // Value for STORE
	TTLSecs int        `json:"ttl_secs,omitempty"`  // TTL for STORE
}

// DHTResponse is the wire format for an inbound DHT RPC response.
type DHTResponse struct {
	Type     DHTRPCType    `json:"type"`
	Sender   DHTContact    `json:"sender"`
	Contacts []*DHTContact `json:"contacts,omitempty"` // FIND_NODE result
	Value    string        `json:"value,omitempty"`     // FIND_VALUE result
	Found    bool          `json:"found,omitempty"`     // Whether FIND_VALUE found the key
	Error    string        `json:"error,omitempty"`
}

// ============================================================================
// DHT STORED VALUE
// ============================================================================

// dhtStoredValue is a value stored in the local DHT key-value store.
type dhtStoredValue struct {
	Value     string
	ExpiresAt time.Time
	StoredAt  time.Time
}

// ============================================================================
// DHT NODE
// ============================================================================

// DHT is the Kademlia DHT implementation for wide-area node discovery.
// It maintains a routing table, a local key-value store, and integrates
// with the PeerRegistry to make discovered nodes available for query routing.
type DHT struct {
	localID      DHTNodeID
	localContact DHTContact
	routingTable *DHTRoutingTable
	registry     PeerRegistry
	logger       *slog.Logger
	client       *http.Client
	ctx          context.Context

	// store holds key-value pairs stored in this node's portion of the DHT.
	store   map[string]*dhtStoredValue
	storeMu sync.RWMutex

	// seeds are bootstrap addresses to contact on startup.
	seeds []string

	stopCh chan struct{}
	wg     sync.WaitGroup
}

// DHTConfig holds configuration for the DHT subsystem.
type DHTConfig struct {
	// NodeID is the Mycelium node ID string (used to derive the DHT ID).
	NodeID string

	// ListenPort is the port this node listens on.
	ListenPort int

	// Address is this node's externally reachable address ("host:port").
	// If empty, defaults to ":<ListenPort>".
	Address string

	// Seeds are addresses of known DHT nodes to bootstrap from.
	// Format: "host:port". Can be empty if mDNS provides initial peers.
	Seeds []string
}

// NewDHT creates a new DHT instance. Call Start to begin background operations
// (bootstrap, refresh, republish). The DHT registers HTTP handlers for
// incoming RPCs via RegisterRoutes.
func NewDHT(ctx context.Context, cfg DHTConfig, registry PeerRegistry, logger *slog.Logger) *DHT {
	localID := DHTNodeIDFromString(cfg.NodeID)

	address := cfg.Address
	if address == "" {
		address = fmt.Sprintf(":%d", cfg.ListenPort)
	}

	d := &DHT{
		localID: localID,
		localContact: DHTContact{
			ID:      localID,
			NodeID:  cfg.NodeID,
			Address: address,
		},
		routingTable: NewDHTRoutingTable(localID),
		registry:     registry,
		logger:       logger.With("subsystem", "dht", "dht_id", localID.Hex()[:12]),
		client: &http.Client{
			Timeout: dhtRPCTimeout,
		},
		ctx:    ctx,
		store:  make(map[string]*dhtStoredValue),
		seeds:  cfg.Seeds,
		stopCh: make(chan struct{}),
	}

	return d
}

// Start begins the DHT background operations: bootstrap from seeds,
// periodic bucket refresh, and value republishing.
func (d *DHT) Start() {
	d.wg.Add(1)
	go d.bootstrapAndMaintain()

	d.logger.Info("DHT started",
		"local_id", d.localID.Hex()[:12],
		"seeds", len(d.seeds),
		"refresh_interval", dhtRefreshInterval,
	)
}

// Stop shuts down all DHT background goroutines.
func (d *DHT) Stop() {
	close(d.stopCh)
	d.wg.Wait()
	d.logger.Info("DHT stopped")
}

// RegisterRoutes attaches DHT RPC HTTP endpoints to the given mux.
func (d *DHT) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /mesh/dht/rpc", d.handleRPC)
	d.logger.Info("DHT RPC endpoint registered", "endpoint", "POST /mesh/dht/rpc")
}

// RoutingTableSize returns the total number of contacts in the routing table.
func (d *DHT) RoutingTableSize() int {
	return d.routingTable.TotalContacts()
}

// LocalID returns this node's DHT identifier.
func (d *DHT) LocalID() DHTNodeID {
	return d.localID
}

// ============================================================================
// BOOTSTRAP AND MAINTENANCE
// ============================================================================

// bootstrapAndMaintain runs the initial bootstrap followed by periodic
// maintenance (bucket refresh, value expiry, republish).
func (d *DHT) bootstrapAndMaintain() {
	defer d.wg.Done()

	// Phase 1: Bootstrap from seed nodes.
	d.bootstrap()

	// Phase 2: Periodic maintenance.
	refreshTicker := time.NewTicker(dhtRefreshInterval)
	defer refreshTicker.Stop()

	republishTicker := time.NewTicker(dhtRepublishInterval)
	defer republishTicker.Stop()

	for {
		select {
		case <-d.ctx.Done():
			return
		case <-d.stopCh:
			return
		case <-refreshTicker.C:
			d.refreshStaleBuckets()
			d.expireValues()
		case <-republishTicker.C:
			d.republishValues()
		}
	}
}

// bootstrap contacts seed nodes and performs an iterative lookup for our own
// ID to populate the routing table. Also seeds from mDNS-discovered peers
// already in the registry.
func (d *DHT) bootstrap() {
	d.logger.Info("DHT bootstrap starting", "seeds", len(d.seeds))

	// Contact seed nodes.
	for _, addr := range d.seeds {
		contact := &DHTContact{
			ID:      DHTNodeIDFromString(addr), // Temporary ID until we learn the real one.
			NodeID:  "seed-" + addr,
			Address: addr,
		}

		resp, err := d.sendPing(contact)
		if err != nil {
			d.logger.Warn("DHT seed unreachable", "address", addr, "error", err)
			continue
		}

		// Update with the real contact info from the response.
		d.routingTable.Update(&resp.Sender, nil)
		d.logger.Info("DHT seed contacted", "address", addr, "peer_id", resp.Sender.ID.Hex()[:12])
	}

	// Also seed from any peers already in the registry (from mDNS).
	for _, peer := range d.registry.List() {
		contact := &DHTContact{
			ID:       DHTNodeIDFromString(peer.NodeID),
			NodeID:   peer.NodeID,
			Address:  peer.Address,
			LastSeen: peer.LastSeen,
		}
		d.routingTable.Update(contact, nil)
	}

	// Perform an iterative FIND_NODE for our own ID to populate nearby buckets.
	d.iterativeFindNode(d.localID)

	d.logger.Info("DHT bootstrap complete",
		"routing_table_size", d.routingTable.TotalContacts(),
	)
}

// refreshStaleBuckets performs a FIND_NODE for a random ID in each stale
// bucket to keep the routing table fresh.
func (d *DHT) refreshStaleBuckets() {
	stale := d.routingTable.StaleBuckets()
	if len(stale) == 0 {
		return
	}

	d.logger.Debug("DHT refreshing stale buckets", "count", len(stale))

	for _, idx := range stale {
		// Generate a random ID that would fall into this bucket.
		targetID := d.randomIDForBucket(idx)
		d.iterativeFindNode(targetID)
	}
}

// randomIDForBucket generates a random DHT ID that would map to the given
// bucket index relative to our local ID.
func (d *DHT) randomIDForBucket(bucketIdx int) DHTNodeID {
	// The bucket index tells us the position of the highest differing bit.
	// Generate a random ID and set/clear bits so the XOR distance falls
	// into the correct bucket.
	target := DHTNodeIDRandom()

	// Calculate the byte and bit position for the bucket index.
	// bucketIdx 159 = closest (bit 0 differs), 0 = farthest (bit 159 differs).
	bitPosition := (dhtBucketCount - 1) - bucketIdx
	byteIdx := bitPosition / 8
	bitIdx := uint(7 - (bitPosition % 8))

	// Copy our local ID and flip the target bit.
	copy(target[:], d.localID[:])
	target[byteIdx] ^= 1 << bitIdx

	// Randomize all less-significant bits.
	randBytes := make([]byte, dhtKeySize-byteIdx-1)
	rand.Read(randBytes)
	copy(target[byteIdx+1:], randBytes)

	return target
}

// ============================================================================
// ITERATIVE LOOKUPS
// ============================================================================

// iterativeFindNode performs a Kademlia iterative FIND_NODE lookup for the
// target ID. It queries alpha nodes in parallel at each step, converging
// on the k closest nodes. Discovered nodes are added to the routing table
// and, if they are Mycelium nodes, registered in the PeerRegistry.
func (d *DHT) iterativeFindNode(target DHTNodeID) []*DHTContact {
	// Start with the k closest nodes we already know.
	closest := d.routingTable.FindClosest(target, dhtK)
	if len(closest) == 0 {
		return nil
	}

	queried := make(map[DHTNodeID]bool)
	queried[d.localID] = true // Don't query ourselves.

	for iteration := 0; iteration < dhtIterativeLookupMax; iteration++ {
		// Select up to alpha unqueried contacts from the closest set.
		var toQuery []*DHTContact
		for _, c := range closest {
			if !queried[c.ID] {
				toQuery = append(toQuery, c)
				if len(toQuery) >= dhtAlpha {
					break
				}
			}
		}

		if len(toQuery) == 0 {
			break // All closest have been queried — converged.
		}

		// Query in parallel.
		type findResult struct {
			contacts []*DHTContact
			from     DHTNodeID
		}
		results := make(chan findResult, len(toQuery))

		for _, contact := range toQuery {
			queried[contact.ID] = true
			go func(c *DHTContact) {
				resp, err := d.sendFindNode(c, target)
				if err != nil {
					d.logger.Debug("DHT FIND_NODE failed",
						"target_id", target.Hex()[:12],
						"peer", c.Address,
						"error", err,
					)
					results <- findResult{from: c.ID}
					return
				}
				results <- findResult{contacts: resp.Contacts, from: c.ID}
			}(contact)
		}

		// Collect results.
		for range toQuery {
			res := <-results
			for _, newContact := range res.contacts {
				if newContact.ID == d.localID {
					continue
				}
				d.routingTable.Update(newContact, nil)
				d.registerDHTContact(newContact)
			}
		}

		// Re-sort the full set of closest contacts.
		closest = d.routingTable.FindClosest(target, dhtK)
	}

	return closest
}

// iterativeFindValue performs an iterative FIND_VALUE lookup. If any node
// has the value, it is returned immediately. Otherwise, falls back to
// FIND_NODE behavior and returns nil.
func (d *DHT) iterativeFindValue(key string) (string, bool) {
	target := DHTNodeIDFromString(key)
	closest := d.routingTable.FindClosest(target, dhtK)
	if len(closest) == 0 {
		return "", false
	}

	queried := make(map[DHTNodeID]bool)
	queried[d.localID] = true

	// Check local store first.
	if val, ok := d.getLocal(key); ok {
		return val, true
	}

	for iteration := 0; iteration < dhtIterativeLookupMax; iteration++ {
		var toQuery []*DHTContact
		for _, c := range closest {
			if !queried[c.ID] {
				toQuery = append(toQuery, c)
				if len(toQuery) >= dhtAlpha {
					break
				}
			}
		}

		if len(toQuery) == 0 {
			break
		}

		type valueResult struct {
			value    string
			found    bool
			contacts []*DHTContact
		}
		results := make(chan valueResult, len(toQuery))

		for _, contact := range toQuery {
			queried[contact.ID] = true
			go func(c *DHTContact) {
				resp, err := d.sendFindValue(c, key)
				if err != nil {
					results <- valueResult{}
					return
				}
				results <- valueResult{
					value:    resp.Value,
					found:    resp.Found,
					contacts: resp.Contacts,
				}
			}(contact)
		}

		for range toQuery {
			res := <-results
			if res.found {
				return res.value, true
			}
			for _, newContact := range res.contacts {
				if newContact.ID != d.localID {
					d.routingTable.Update(newContact, nil)
				}
			}
		}

		closest = d.routingTable.FindClosest(target, dhtK)
	}

	return "", false
}

// ============================================================================
// STORE AND RETRIEVE
// ============================================================================

// Store stores a key-value pair in the DHT by finding the k closest nodes
// to the key's hash and sending STORE RPCs to each of them.
func (d *DHT) Store(key, value string, ttl time.Duration) error {
	target := DHTNodeIDFromString(key)

	// Store locally.
	d.storeLocal(key, value, ttl)

	// Find the k closest nodes and store on each.
	closest := d.iterativeFindNode(target)
	if len(closest) == 0 {
		d.logger.Debug("DHT store: no peers to replicate to", "key", key)
		return nil
	}

	var wg sync.WaitGroup
	var stored int64
	var mu sync.Mutex

	for _, contact := range closest {
		wg.Add(1)
		go func(c *DHTContact) {
			defer wg.Done()
			if err := d.sendStore(c, key, value, ttl); err != nil {
				d.logger.Debug("DHT STORE failed",
					"peer", c.Address,
					"key", key,
					"error", err,
				)
				return
			}
			mu.Lock()
			stored++
			mu.Unlock()
		}(contact)
	}
	wg.Wait()

	d.logger.Info("DHT store complete",
		"key", key,
		"replicas", stored,
		"target_replicas", len(closest),
	)

	return nil
}

// FindValue looks up a value by key in the DHT.
func (d *DHT) FindValue(key string) (string, bool) {
	return d.iterativeFindValue(key)
}

// storeLocal saves a value in the local key-value store.
func (d *DHT) storeLocal(key, value string, ttl time.Duration) {
	d.storeMu.Lock()
	defer d.storeMu.Unlock()

	d.store[key] = &dhtStoredValue{
		Value:     value,
		ExpiresAt: time.Now().Add(ttl),
		StoredAt:  time.Now(),
	}
}

// getLocal retrieves a value from the local key-value store.
func (d *DHT) getLocal(key string) (string, bool) {
	d.storeMu.RLock()
	defer d.storeMu.RUnlock()

	v, ok := d.store[key]
	if !ok {
		return "", false
	}
	if time.Now().After(v.ExpiresAt) {
		return "", false
	}
	return v.Value, true
}

// expireValues removes expired entries from the local store.
func (d *DHT) expireValues() {
	d.storeMu.Lock()
	defer d.storeMu.Unlock()

	now := time.Now()
	for key, v := range d.store {
		if now.After(v.ExpiresAt) {
			delete(d.store, key)
		}
	}
}

// republishValues re-stores all local values to maintain replication
// as nodes join and leave the network.
func (d *DHT) republishValues() {
	d.storeMu.RLock()
	var entries []struct {
		key   string
		value string
		ttl   time.Duration
	}
	now := time.Now()
	for key, v := range d.store {
		remaining := v.ExpiresAt.Sub(now)
		if remaining > 0 {
			entries = append(entries, struct {
				key   string
				value string
				ttl   time.Duration
			}{key, v.Value, remaining})
		}
	}
	d.storeMu.RUnlock()

	for _, entry := range entries {
		target := DHTNodeIDFromString(entry.key)
		closest := d.routingTable.FindClosest(target, dhtK)
		for _, contact := range closest {
			go d.sendStore(contact, entry.key, entry.value, entry.ttl)
		}
	}

	if len(entries) > 0 {
		d.logger.Debug("DHT republished values", "count", len(entries))
	}
}

// ============================================================================
// PEER REGISTRY INTEGRATION
// ============================================================================

// registerDHTContact registers a DHT-discovered contact in the PeerRegistry
// so it becomes available for query routing and load balancing.
func (d *DHT) registerDHTContact(contact *DHTContact) {
	if contact == nil || contact.NodeID == "" || contact.Address == "" {
		return
	}

	// Skip contacts that look like placeholders.
	if len(contact.NodeID) > 5 && contact.NodeID[:5] == "seed-" {
		return
	}

	peer := &Peer{
		NodeID:     contact.NodeID,
		Address:    contact.Address,
		LastSeen:   contact.LastSeen,
		Reputation: 0.5, // Start at neutral — the health checker will validate.
	}

	d.registry.Register(peer)
}

// SeedFromRegistry populates the DHT routing table with peers already
// known to the PeerRegistry (e.g., from mDNS discovery). This bridges
// the two discovery mechanisms.
func (d *DHT) SeedFromRegistry() {
	peers := d.registry.List()
	seeded := 0
	for _, peer := range peers {
		contact := &DHTContact{
			ID:       DHTNodeIDFromString(peer.NodeID),
			NodeID:   peer.NodeID,
			Address:  peer.Address,
			LastSeen: peer.LastSeen,
		}
		if d.routingTable.Update(contact, nil) {
			seeded++
		}
	}

	if seeded > 0 {
		d.logger.Info("DHT seeded from registry", "peers_added", seeded)
	}
}

// ============================================================================
// RPC SENDING
// ============================================================================

// sendPing sends a PING RPC to a remote node.
func (d *DHT) sendPing(target *DHTContact) (*DHTResponse, error) {
	req := &DHTRequest{
		Type:   DHTRPCPing,
		Sender: d.localContact,
	}
	return d.sendRPC(target.Address, req)
}

// sendFindNode sends a FIND_NODE RPC to a remote node.
func (d *DHT) sendFindNode(target *DHTContact, findID DHTNodeID) (*DHTResponse, error) {
	req := &DHTRequest{
		Type:   DHTRPCFindNode,
		Sender: d.localContact,
		Target: findID.Hex(),
	}
	return d.sendRPC(target.Address, req)
}

// sendFindValue sends a FIND_VALUE RPC to a remote node.
func (d *DHT) sendFindValue(target *DHTContact, key string) (*DHTResponse, error) {
	req := &DHTRequest{
		Type:   DHTRPCFindValue,
		Sender: d.localContact,
		Key:    key,
	}
	return d.sendRPC(target.Address, req)
}

// sendStore sends a STORE RPC to a remote node.
func (d *DHT) sendStore(target *DHTContact, key, value string, ttl time.Duration) error {
	req := &DHTRequest{
		Type:    DHTRPCStore,
		Sender:  d.localContact,
		Key:     key,
		Value:   value,
		TTLSecs: int(ttl.Seconds()),
	}
	_, err := d.sendRPC(target.Address, req)
	return err
}

// sendRPC sends a DHT RPC to a remote address and returns the response.
func (d *DHT) sendRPC(address string, req *DHTRequest) (*DHTResponse, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("dht: marshal RPC: %w", err)
	}

	url := fmt.Sprintf("http://%s/mesh/dht/rpc", address)

	ctx, cancel := context.WithTimeout(d.ctx, dhtRPCTimeout)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, jsonReader(body))
	if err != nil {
		return nil, fmt.Errorf("dht: create request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("X-Mycelium-DHT-RPC", string(req.Type))

	resp, err := d.client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("dht: RPC to %s: %w", address, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("dht: RPC to %s returned %d: %s", address, resp.StatusCode, string(errBody))
	}

	var dhtResp DHTResponse
	if err := json.NewDecoder(resp.Body).Decode(&dhtResp); err != nil {
		return nil, fmt.Errorf("dht: decode response from %s: %w", address, err)
	}

	if dhtResp.Error != "" {
		return nil, fmt.Errorf("dht: remote error from %s: %s", address, dhtResp.Error)
	}

	// Update routing table with the sender's info.
	d.routingTable.Update(&dhtResp.Sender, nil)

	return &dhtResp, nil
}

// ============================================================================
// RPC HANDLING (INCOMING)
// ============================================================================

// handleRPC processes incoming DHT RPC requests.
func (d *DHT) handleRPC(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 64*1024))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, DHTResponse{
			Error: "failed to read request body",
		})
		return
	}
	defer r.Body.Close()

	var req DHTRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, DHTResponse{
			Error: fmt.Sprintf("invalid JSON: %v", err),
		})
		return
	}

	// Always update routing table with the sender.
	d.routingTable.Update(&req.Sender, nil)
	d.registerDHTContact(&req.Sender)

	var resp DHTResponse
	resp.Type = req.Type
	resp.Sender = d.localContact

	switch req.Type {
	case DHTRPCPing:
		// PING: just respond with our contact info.
		// resp.Sender is already set.

	case DHTRPCFindNode:
		target, err := dhtIDFromHex(req.Target)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, DHTResponse{
				Error: fmt.Sprintf("invalid target ID: %v", err),
			})
			return
		}
		resp.Contacts = d.routingTable.FindClosest(target, dhtK)

	case DHTRPCFindValue:
		if val, ok := d.getLocal(req.Key); ok {
			resp.Value = val
			resp.Found = true
		} else {
			// Return closest contacts instead.
			target := DHTNodeIDFromString(req.Key)
			resp.Contacts = d.routingTable.FindClosest(target, dhtK)
			resp.Found = false
		}

	case DHTRPCStore:
		if req.Key == "" {
			writeJSON(w, http.StatusBadRequest, DHTResponse{
				Error: "key is required for STORE",
			})
			return
		}
		ttl := time.Duration(req.TTLSecs) * time.Second
		if ttl <= 0 {
			ttl = 1 * time.Hour
		}
		d.storeLocal(req.Key, req.Value, ttl)
		d.logger.Debug("DHT STORE received", "key", req.Key, "ttl", ttl)

	default:
		writeJSON(w, http.StatusBadRequest, DHTResponse{
			Error: fmt.Sprintf("unknown RPC type: %s", req.Type),
		})
		return
	}

	writeJSON(w, http.StatusOK, resp)
}

// ============================================================================
// HELPERS
// ============================================================================

// dhtIDFromHex parses a hex-encoded string into a DHTNodeID.
func dhtIDFromHex(s string) (DHTNodeID, error) {
	var id DHTNodeID
	decoded, err := hex.DecodeString(s)
	if err != nil {
		return id, fmt.Errorf("invalid hex: %w", err)
	}
	if len(decoded) != dhtKeySize {
		return id, fmt.Errorf("expected %d bytes, got %d", dhtKeySize, len(decoded))
	}
	copy(id[:], decoded)
	return id, nil
}

// jsonReader wraps a byte slice in a reader for HTTP request bodies.
func jsonReader(data []byte) io.Reader {
	return readerFromBytes(data)
}

// readerFromBytes returns an io.Reader over the given byte slice.
// This avoids importing bytes just for bytes.NewReader in this file.
type byteReader struct {
	data []byte
	pos  int
}

func readerFromBytes(data []byte) io.Reader {
	return &byteReader{data: data}
}

func (r *byteReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.data) {
		return 0, io.EOF
	}
	n := copy(p, r.data[r.pos:])
	r.pos += n
	return n, nil
}
