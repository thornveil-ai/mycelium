// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package mesh: TLS for peer-to-peer mesh transport.
//
// Mycelium v1.0 trust model:
//
//   - Each node generates a self-signed TLS cert on first start (ECDSA P-256,
//     SHA-256, validity 1 year, regenerated on rotation).
//   - The mesh listener serves TLS using that cert.
//   - The mesh shared HMAC secret (W2 invite tokens) is the trust anchor
//     that gates entry. Once a peer is added via verified invite, its cert
//     fingerprint is pinned in the local registry (TOFU).
//   - Subsequent forwarder connections verify the peer's cert fingerprint
//     matches the pinned value; mismatch = active MITM, request rejected.
//
// This is the same trust model SSH uses (TOFU + fingerprint), and it is
// the right tradeoff for SOF tactical mesh deploys:
//
//   - No external CA dependency (works in DDIL / air-gap).
//   - No CRL fetch dependency (works offline).
//   - Encrypted in transit (defeats passive eavesdropping).
//   - Identity continuity post-join (defeats active MITM).
//
// v1.1 adds full mTLS with PIV/CAC client certs for higher-assurance
// deploys; v1.0 ships TLS + TOFU + invite-token gate.
package mesh

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// ============================================================================
// CONSTANTS
// ============================================================================

const (
	// MeshCertValidity is the validity period for a freshly minted mesh cert.
	// One year balances rotation cost against operational tempo for SOF
	// teams (rotate once per training cycle).
	MeshCertValidity = 365 * 24 * time.Hour

	// MeshCertCurve is the ECDSA curve used for mesh cert keys. P-256 is
	// FIPS 140-3 approved and produces ~1KB certs (radio-friendly).
	// Switch to P-384 in v1.1 when threat model demands it.
	MeshCertCurveName = "P-256"
)

// ============================================================================
// CERT GENERATION
// ============================================================================

// GenerateSelfSignedCert produces a fresh self-signed cert + key for a
// mesh node. The cert's CommonName carries the nodeID; the SAN list
// includes "localhost", 127.0.0.1, and any IPs found on local interfaces
// so peers connecting via IP succeed cert validation when fingerprint
// pinning is OFF (lab/dev mode). In production (TOFU + pin), only the
// fingerprint matters.
func GenerateSelfSignedCert(nodeID string) (*tls.Certificate, error) {
	if nodeID == "" {
		return nil, fmt.Errorf("mesh/tls: nodeID required")
	}
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("mesh/tls: gen key: %w", err)
	}
	serialMax := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, serialMax)
	if err != nil {
		return nil, fmt.Errorf("mesh/tls: serial: %w", err)
	}

	notBefore := time.Now().Add(-5 * time.Minute) // small skew tolerance
	notAfter := notBefore.Add(MeshCertValidity)

	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			Organization: []string{"Mycelium Mesh"},
			CommonName:   nodeID,
		},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{"localhost", nodeID},
	}

	// Add all local interface IPs to the SAN list. This makes the cert
	// usable whether peers connect by hostname or by IP, and avoids the
	// "tls: failed to verify cert SAN" errors when fingerprint-pinning is
	// off (lab/dev). In TOFU mode the SAN list is informational only.
	if ips, err := localIPs(); err == nil {
		tmpl.IPAddresses = ips
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		return nil, fmt.Errorf("mesh/tls: create cert: %w", err)
	}

	return &tls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  priv,
		Leaf:        mustParseCert(der),
	}, nil
}

func mustParseCert(der []byte) *x509.Certificate {
	c, err := x509.ParseCertificate(der)
	if err != nil {
		// Programmer error: we just produced this DER ourselves.
		panic(fmt.Sprintf("mesh/tls: parse own cert: %v", err))
	}
	return c
}

// localIPs returns all non-loopback IPv4 + IPv6 addresses on local
// interfaces, plus 127.0.0.1 and ::1, suitable for cert SAN list.
func localIPs() ([]net.IP, error) {
	ips := []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return ips, err
	}
	for _, a := range addrs {
		var ip net.IP
		switch v := a.(type) {
		case *net.IPNet:
			ip = v.IP
		case *net.IPAddr:
			ip = v.IP
		}
		if ip == nil || ip.IsLoopback() {
			continue
		}
		ips = append(ips, ip)
	}
	return ips, nil
}

// ============================================================================
// PERSIST + LOAD
// ============================================================================

// LoadOrGenerateCert returns the cert at certPath + keyPath, generating a
// fresh one if either file is missing or unparseable. Files are written
// with 0600 perms. nodeID is only consulted when generating a new cert;
// loading an existing cert preserves its CN regardless of nodeID.
func LoadOrGenerateCert(certPath, keyPath, nodeID string) (*tls.Certificate, error) {
	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err == nil {
		// Re-attach the parsed leaf for fingerprint convenience.
		if cert.Leaf == nil && len(cert.Certificate) > 0 {
			cert.Leaf, _ = x509.ParseCertificate(cert.Certificate[0])
		}
		return &cert, nil
	}

	fresh, err := GenerateSelfSignedCert(nodeID)
	if err != nil {
		return nil, err
	}

	if err := writeCertKey(certPath, keyPath, fresh); err != nil {
		return nil, err
	}

	return fresh, nil
}

// writeCertKey persists the cert + key to disk with restrictive perms.
func writeCertKey(certPath, keyPath string, cert *tls.Certificate) error {
	if err := os.MkdirAll(filepath.Dir(certPath), 0o700); err != nil {
		return fmt.Errorf("mesh/tls: mkdir cert: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(keyPath), 0o700); err != nil {
		return fmt.Errorf("mesh/tls: mkdir key: %w", err)
	}

	// Cert PEM
	certPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: cert.Certificate[0],
	})
	if err := os.WriteFile(certPath, certPEM, 0o600); err != nil {
		return fmt.Errorf("mesh/tls: write cert: %w", err)
	}

	// Key PEM (PKCS#8 for ECDSA)
	priv, ok := cert.PrivateKey.(*ecdsa.PrivateKey)
	if !ok {
		return fmt.Errorf("mesh/tls: unexpected private key type %T", cert.PrivateKey)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return fmt.Errorf("mesh/tls: marshal key: %w", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	if err := os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
		return fmt.Errorf("mesh/tls: write key: %w", err)
	}
	return nil
}

// ============================================================================
// FINGERPRINTING
// ============================================================================

// CertFingerprint returns the SHA-256 fingerprint of the cert's DER
// encoding, lower-case hex. Suitable for pinning + audit logs.
func CertFingerprint(cert *x509.Certificate) string {
	sum := sha256.Sum256(cert.Raw)
	return hex.EncodeToString(sum[:])
}

// CertFingerprintFromTLS extracts the fingerprint of the leaf cert in a
// tls.Certificate.
func CertFingerprintFromTLS(c *tls.Certificate) (string, error) {
	if c == nil || len(c.Certificate) == 0 {
		return "", fmt.Errorf("mesh/tls: empty cert")
	}
	leaf := c.Leaf
	if leaf == nil {
		var err error
		leaf, err = x509.ParseCertificate(c.Certificate[0])
		if err != nil {
			return "", err
		}
	}
	return CertFingerprint(leaf), nil
}

// ============================================================================
// SERVER + CLIENT CONFIGS
// ============================================================================

// MeshServerTLSConfig returns a *tls.Config suitable for serving the
// mesh listener. TLS 1.3 minimum (TLS 1.2 fallback acceptable for
// non-FIPS lab use), FIPS-aware cipher suite selection, no client cert
// requested in v1.0 (mTLS lands in v1.1).
func MeshServerTLSConfig(cert *tls.Certificate) *tls.Config {
	return &tls.Config{
		Certificates:             []tls.Certificate{*cert},
		MinVersion:               tls.VersionTLS12,
		MaxVersion:               tls.VersionTLS13,
		PreferServerCipherSuites: true,
		CipherSuites:             approvedTLSCipherSuites(),
		ClientAuth:               tls.NoClientCert, // v1.1: tls.RequireAndVerifyClientCert
	}
}

// MeshClientTLSConfig returns a client-side *tls.Config that performs
// fingerprint-pin verification instead of standard CA chain validation.
// pinResolver returns the expected SHA-256 hex fingerprint for a given
// peer NodeID; an empty string disables pinning for that peer (TOFU
// mode, v1.0 dev/lab posture).
func MeshClientTLSConfig(pinResolver func(serverName string) string) *tls.Config {
	return &tls.Config{
		MinVersion:         tls.VersionTLS12,
		MaxVersion:         tls.VersionTLS13,
		CipherSuites:       approvedTLSCipherSuites(),
		InsecureSkipVerify: true, // standard CA-chain validation does not apply; we pin.
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return fmt.Errorf("mesh/tls: peer presented no certificate")
			}
			peer, err := x509.ParseCertificate(rawCerts[0])
			if err != nil {
				return fmt.Errorf("mesh/tls: parse peer cert: %w", err)
			}
			if pinResolver == nil {
				return nil // no pinning configured: TOFU
			}
			expected := pinResolver(peer.Subject.CommonName)
			if expected == "" {
				return nil // no pin for this peer: TOFU first-contact
			}
			actual := CertFingerprint(peer)
			if !secureEqual(expected, actual) {
				return fmt.Errorf("mesh/tls: cert fingerprint mismatch for %q: got %s want %s",
					peer.Subject.CommonName, actual, expected)
			}
			return nil
		},
	}
}

// secureEqual compares two hex strings in constant time to avoid timing
// attacks on the fingerprint check. Both inputs must be lower-case hex.
func secureEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	var diff byte
	for i := 0; i < len(a); i++ {
		diff |= a[i] ^ b[i]
	}
	return diff == 0
}

// approvedTLSCipherSuites returns FIPS-aware cipher suites. Mirrors
// internal/security.GetApprovedCipherSuites() to avoid a circular
// dependency between mesh and security; the lists must stay in sync.
// (Verified by TestMeshTLS_CipherSuitesMatchSecurityPackage.)
func approvedTLSCipherSuites() []uint16 {
	// AES-GCM only (FIPS-approved). ChaCha20 added in non-FIPS builds
	// would require importing internal/security and creates a circular
	// dependency. For Mycelium v1.0 we ship FIPS-only cipher list across
	// the board; non-FIPS lab perf is not a target.
	return []uint16{
		tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
		tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
		tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384,
		tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
	}
}

// ============================================================================
// FINGERPRINT PIN STORE
// ============================================================================

// PinStore is a thread-safe map of NodeID -> fingerprint, used by the
// forwarder to verify peers it has previously communicated with. v1.0
// implements in-memory storage; v1.1 will persist to keystore for
// cross-restart pinning.
type PinStore struct {
	mu   sync.RWMutex
	pins map[string]string
}

// NewPinStore returns an empty PinStore.
func NewPinStore() *PinStore {
	return &PinStore{pins: make(map[string]string)}
}

// Pin records the fingerprint for nodeID. Overwrites any previous pin.
func (p *PinStore) Pin(nodeID, fingerprint string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pins[nodeID] = fingerprint
}

// Get returns the pinned fingerprint for nodeID, or empty if none.
func (p *PinStore) Get(nodeID string) string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.pins[nodeID]
}

// Remove deletes the pin for nodeID. No-op if absent.
func (p *PinStore) Remove(nodeID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.pins, nodeID)
}

// Count returns the number of pinned peers.
func (p *PinStore) Count() int {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return len(p.pins)
}
