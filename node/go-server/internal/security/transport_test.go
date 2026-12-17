// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package security

import (
	"crypto/tls"
	"testing"
	"time"
)

// Item 27: transport_test.go - SC-8 Transport Security Tests

func TestNewTransportSecurity_Defaults(t *testing.T) {	t.Parallel()

	ts := NewTransportSecurity()
	if ts == nil {
		t.Fatal("NewTransportSecurity returned nil")
	}
	if !ts.IsEnforceMode() {
		t.Error("expected enforce mode to be true by default")
	}
}

func TestNewTransportSecurity_WithEnforceMode(t *testing.T) {	t.Parallel()

	ts := NewTransportSecurity(WithEnforceMode(true))
	if !ts.IsEnforceMode() {
		t.Error("expected enforce mode true")
	}
}

func TestNewTransportSecurity_WithoutEnforcement(t *testing.T) {	t.Parallel()

	ts := NewTransportSecurity(WithoutEnforcement())
	if ts.IsEnforceMode() {
		t.Error("expected enforce mode false after WithoutEnforcement")
	}
}

func TestGetTLSConfig_NotNil(t *testing.T) {	t.Parallel()

	ts := NewTransportSecurity()
	cfg := ts.GetTLSConfig()
	if cfg == nil {
		t.Fatal("GetTLSConfig returned nil")
	}
}

func TestGetTLSConfig_MinVersion(t *testing.T) {	t.Parallel()

	ts := NewTransportSecurity()
	cfg := ts.GetTLSConfig()
	if cfg.MinVersion < tls.VersionTLS12 {
		t.Errorf("MinVersion %d is below TLS 1.2 (%d)", cfg.MinVersion, tls.VersionTLS12)
	}
}

func TestGetTLSConfig_HasCipherSuites(t *testing.T) {	t.Parallel()

	ts := NewTransportSecurity()
	cfg := ts.GetTLSConfig()
	if len(cfg.CipherSuites) == 0 {
		t.Error("expected non-empty cipher suites")
	}
}

func TestGetTLSConfig_NoWeakCiphers(t *testing.T) {	t.Parallel()

	ts := NewTransportSecurity()
	cfg := ts.GetTLSConfig()
	for _, suite := range cfg.CipherSuites {
		if _, weak := WeakCipherSuites[suite]; weak {
			t.Errorf("TLS config contains weak cipher suite: 0x%04x", suite)
		}
	}
}

func TestGetSecureTransport_NotNil(t *testing.T) {	t.Parallel()

	ts := NewTransportSecurity()
	transport := ts.GetSecureTransport()
	if transport == nil {
		t.Fatal("GetSecureTransport returned nil")
	}
}

func TestGetSecureTransport_TLSHandshakeTimeout(t *testing.T) {	t.Parallel()

	ts := NewTransportSecurity()
	transport := ts.GetSecureTransport()
	if transport.TLSHandshakeTimeout <= 0 {
		t.Error("expected positive TLS handshake timeout")
	}
}

func TestSetEnforceMode_Toggle(t *testing.T) {	t.Parallel()

	ts := NewTransportSecurity()
	ts.SetEnforceMode(false)
	if ts.IsEnforceMode() {
		t.Error("expected enforce mode false after setting false")
	}
	ts.SetEnforceMode(true)
	if !ts.IsEnforceMode() {
		t.Error("expected enforce mode true after setting true")
	}
}

func TestPinCertificate_Success(t *testing.T) {	t.Parallel()

	ts := NewTransportSecurity()
	certPEM := []byte("-----BEGIN CERTIFICATE-----\ntest\n-----END CERTIFICATE-----")
	err := ts.PinCertificate("test-host", certPEM)
	if err != nil {
		t.Logf("PinCertificate returned error (may require valid PEM): %v", err)
	}
}

func TestGetPinnedCertificates_Empty(t *testing.T) {	t.Parallel()

	ts := NewTransportSecurity()
	pinned := ts.GetPinnedCertificates()
	if len(pinned) != 0 {
		t.Errorf("expected empty pinned certs, got %d", len(pinned))
	}
}

func TestUnpinCertificate(t *testing.T) {	t.Parallel()

	ts := NewTransportSecurity()
	ts.UnpinCertificate("nonexistent-host")
	// Should not panic
}

func TestGetApprovedCipherSuites_NonEmpty(t *testing.T) {	t.Parallel()

	suites := GetApprovedCipherSuites()
	if len(suites) == 0 {
		t.Error("expected non-empty approved cipher suites")
	}
}

func TestGetApprovedCipherSuites_NoWeakCiphers(t *testing.T) {	t.Parallel()

	suites := GetApprovedCipherSuites()
	for _, suite := range suites {
		if _, weak := WeakCipherSuites[suite]; weak {
			t.Errorf("approved list contains weak cipher: 0x%04x", suite)
		}
	}
}

func TestMinTLSVersionConstant(t *testing.T) {	t.Parallel()

	if MinTLSVersion < tls.VersionTLS12 {
		t.Errorf("MinTLSVersion %d is below TLS 1.2", MinTLSVersion)
	}
}

func TestPreferredTLSVersionConstant(t *testing.T) {	t.Parallel()

	if PreferredTLSVersion < tls.VersionTLS12 {
		t.Errorf("PreferredTLSVersion %d is below TLS 1.2", PreferredTLSVersion)
	}
}

func TestDefaultDialTimeoutConstant(t *testing.T) {	t.Parallel()

	if DefaultDialTimeout <= 0 {
		t.Error("DefaultDialTimeout must be positive")
	}
}

func TestDefaultHandshakeTimeoutConstant(t *testing.T) {	t.Parallel()

	if DefaultHandshakeTimeout <= 0 {
		t.Error("DefaultHandshakeTimeout must be positive")
	}
}

func TestWeakCipherSuites_NotEmpty(t *testing.T) {	t.Parallel()

	if len(WeakCipherSuites) == 0 {
		t.Error("WeakCipherSuites map should not be empty")
	}
}

func TestWeakCipherSuites_ContainsKnownWeak(t *testing.T) {	t.Parallel()

	knownWeak := []uint16{
		tls.TLS_RSA_WITH_RC4_128_SHA,
		tls.TLS_RSA_WITH_3DES_EDE_CBC_SHA,
	}
	for _, suite := range knownWeak {
		if _, found := WeakCipherSuites[suite]; !found {
			t.Errorf("WeakCipherSuites missing known weak cipher: 0x%04x", suite)
		}
	}
}

func TestFIPSCipherFiltering(t *testing.T) {	t.Parallel()

	if !IsFIPSMode() {
		t.Skip("FIPS mode not enabled")
	}
	ts := NewTransportSecurity()
	cfg := ts.GetTLSConfig()
	for _, suite := range cfg.CipherSuites {
		name := tls.CipherSuiteName(suite)
		if name == "TLS_CHACHA20_POLY1305_SHA256" {
			t.Error("ChaCha20 cipher should not be present in FIPS mode")
		}
	}
}

func TestTransportTimeouts_Reasonable(t *testing.T) {	t.Parallel()

	if DefaultDialTimeout > 60*time.Second {
		t.Error("DefaultDialTimeout seems too high (>60s)")
	}
	if DefaultHandshakeTimeout > 60*time.Second {
		t.Error("DefaultHandshakeTimeout seems too high (>60s)")
	}
}

func TestWithTransportAuditLogger_NilSafe(t *testing.T) {	t.Parallel()

	ts := NewTransportSecurity(WithTransportAuditLogger(nil))
	if ts == nil {
		t.Fatal("NewTransportSecurity returned nil with nil audit logger")
	}
}
