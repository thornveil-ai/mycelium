// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package network provides network boundary protection and transport security.
package network

import (
	"testing"

	"github.com/jeranaias/mycelium/internal/security"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// =============================================================================
// PACKAGE COMPILATION TESTS
// =============================================================================

// TestPackageCompiles verifies that the network package compiles correctly
// and can access the parent security package for boundary/transport types.
func TestPackageCompiles(t *testing.T) {	t.Parallel()

	policy := security.DefaultNetworkPolicy()
	assert.NotNil(t, policy, "DefaultNetworkPolicy must be accessible from network package")
}

// TestPackageDocumentation verifies the package documentation is accurate
// by checking that the NIST 800-53 SC-7 and SC-8 controls are accessible.
func TestPackageDocumentation(t *testing.T) {	t.Parallel()

	// SC-7: Boundary Protection - verify boundary protection is accessible
	bp := security.NewBoundaryProtection()
	require.NotNil(t, bp, "NewBoundaryProtection must return non-nil")

	// SC-8: Transport Security - verify transport security is accessible
	ts := security.NewTransportSecurity(security.WithoutEnforcement())
	require.NotNil(t, ts, "NewTransportSecurity must return non-nil")
}

// =============================================================================
// DEFAULT NETWORK POLICY TESTS
// =============================================================================

// TestDefaultNetworkPolicy_ReturnsNonNil verifies the default policy is not nil.
func TestDefaultNetworkPolicy_ReturnsNonNil(t *testing.T) {	t.Parallel()

	policy := security.DefaultNetworkPolicy()
	require.NotNil(t, policy, "DefaultNetworkPolicy must return non-nil")
}

// TestDefaultNetworkPolicy_HasAllowedHosts verifies the default policy
// includes sensible allowed hosts for the application.
func TestDefaultNetworkPolicy_HasAllowedHosts(t *testing.T) {	t.Parallel()

	policy := security.DefaultNetworkPolicy()
	require.NotNil(t, policy)
	assert.NotEmpty(t, policy.AllowedHosts,
		"default policy must have allowed hosts")
	assert.Contains(t, policy.AllowedHosts, "localhost",
		"default policy must allow localhost")
	assert.Contains(t, policy.AllowedHosts, "127.0.0.1",
		"default policy must allow 127.0.0.1")
	assert.Contains(t, policy.AllowedHosts, "openrouter.ai",
		"default policy must allow openrouter.ai")
}

// TestDefaultNetworkPolicy_HasAllowedPorts verifies the default policy
// includes the expected allowed ports (HTTPS and Ollama).
func TestDefaultNetworkPolicy_HasAllowedPorts(t *testing.T) {	t.Parallel()

	policy := security.DefaultNetworkPolicy()
	require.NotNil(t, policy)
	assert.NotEmpty(t, policy.AllowedPorts,
		"default policy must have allowed ports")
	assert.Contains(t, policy.AllowedPorts, 443,
		"default policy must allow port 443 (HTTPS)")
	assert.Contains(t, policy.AllowedPorts, 11434,
		"default policy must allow port 11434 (Ollama)")
}

// TestDefaultNetworkPolicy_DefaultDeny verifies IL5 default-deny posture.
func TestDefaultNetworkPolicy_DefaultDeny(t *testing.T) {	t.Parallel()

	policy := security.DefaultNetworkPolicy()
	require.NotNil(t, policy)
	assert.False(t, policy.DefaultAllow,
		"default policy must have DefaultAllow=false for IL5 SC-7 compliance")
}

// TestDefaultNetworkPolicy_HasUpdatedTimestamp verifies the Updated field is set.
func TestDefaultNetworkPolicy_HasUpdatedTimestamp(t *testing.T) {	t.Parallel()

	policy := security.DefaultNetworkPolicy()
	require.NotNil(t, policy)
	assert.False(t, policy.Updated.IsZero(),
		"default policy must have a non-zero Updated timestamp")
}

// =============================================================================
// IsHostAllowed TESTS
// =============================================================================

// TestIsHostAllowed_AllowedHost verifies that hosts in the allowlist pass.
func TestIsHostAllowed_AllowedHost(t *testing.T) {	t.Parallel()

	policy := security.DefaultNetworkPolicy()
	assert.True(t, policy.IsHostAllowed("localhost"),
		"localhost must be allowed by default policy")
	assert.True(t, policy.IsHostAllowed("127.0.0.1"),
		"127.0.0.1 must be allowed by default policy")
	assert.True(t, policy.IsHostAllowed("openrouter.ai"),
		"openrouter.ai must be allowed by default policy")
}

// TestIsHostAllowed_BlockedHost verifies that hosts not in the allowlist
// are denied by default (IL5 default-deny posture).
func TestIsHostAllowed_BlockedHost(t *testing.T) {	t.Parallel()

	policy := security.DefaultNetworkPolicy()
	assert.False(t, policy.IsHostAllowed("evil.com"),
		"unknown host must be denied by default policy")
	assert.False(t, policy.IsHostAllowed("malicious-site.org"),
		"unknown host must be denied by default policy")
}

// TestIsHostAllowed_ExplicitlyBlockedHost verifies that hosts added to the
// blocklist are denied even if they match an allowlist pattern.
func TestIsHostAllowed_ExplicitlyBlockedHost(t *testing.T) {	t.Parallel()

	policy := security.DefaultNetworkPolicy()
	policy.AddBlockedHost("blocked-test.example.com")
	assert.False(t, policy.IsHostAllowed("blocked-test.example.com"),
		"explicitly blocked host must be denied")
}

// TestIsHostAllowed_CaseInsensitive verifies host matching is case-insensitive.
func TestIsHostAllowed_CaseInsensitive(t *testing.T) {	t.Parallel()

	policy := security.DefaultNetworkPolicy()
	assert.True(t, policy.IsHostAllowed("LOCALHOST"),
		"host matching must be case-insensitive")
	assert.True(t, policy.IsHostAllowed("OpenRouter.AI"),
		"host matching must be case-insensitive")
}

// TestIsHostAllowed_BlocklistTakesPrecedence verifies that blocklist is
// checked before allowlist (explicit deny overrides allow).
func TestIsHostAllowed_BlocklistTakesPrecedence(t *testing.T) {	t.Parallel()

	policy := security.DefaultNetworkPolicy()
	// Add localhost to blocklist (it is already in allowlist)
	policy.AddBlockedHost("localhost")
	assert.False(t, policy.IsHostAllowed("localhost"),
		"blocklist must take precedence over allowlist")
}

// =============================================================================
// IsPortAllowed TESTS
// =============================================================================

// TestIsPortAllowed_AllowedPort verifies that allowed ports pass.
func TestIsPortAllowed_AllowedPort(t *testing.T) {	t.Parallel()

	policy := security.DefaultNetworkPolicy()
	assert.True(t, policy.IsPortAllowed(443),
		"port 443 (HTTPS) must be allowed")
	assert.True(t, policy.IsPortAllowed(11434),
		"port 11434 (Ollama) must be allowed")
}

// TestIsPortAllowed_DisallowedPort verifies that non-allowed ports are denied.
func TestIsPortAllowed_DisallowedPort(t *testing.T) {	t.Parallel()

	policy := security.DefaultNetworkPolicy()
	assert.False(t, policy.IsPortAllowed(80),
		"port 80 (HTTP) must not be allowed by default")
	assert.False(t, policy.IsPortAllowed(22),
		"port 22 (SSH) must not be allowed by default")
	assert.False(t, policy.IsPortAllowed(8080),
		"port 8080 must not be allowed by default")
}

// TestIsPortAllowed_EmptyPortList verifies that an empty port list
// allows all ports (no restrictions).
func TestIsPortAllowed_EmptyPortList(t *testing.T) {	t.Parallel()

	policy := &security.NetworkPolicy{
		AllowedPorts: []int{},
	}
	assert.True(t, policy.IsPortAllowed(12345),
		"empty port list should allow any port")
}

// =============================================================================
// POLICY MUTATION TESTS
// =============================================================================

// TestAddAllowedHost verifies adding a host to the allowlist.
func TestAddAllowedHost(t *testing.T) {	t.Parallel()

	policy := security.DefaultNetworkPolicy()
	policy.AddAllowedHost("new-api.example.com")
	assert.True(t, policy.IsHostAllowed("new-api.example.com"),
		"newly added host must be allowed")
}

// TestAddAllowedHost_NoDuplicates verifies adding the same host twice
// does not create duplicates in the list.
func TestAddAllowedHost_NoDuplicates(t *testing.T) {	t.Parallel()

	policy := security.DefaultNetworkPolicy()
	originalLen := len(policy.AllowedHosts)
	policy.AddAllowedHost("localhost") // already in the default list
	assert.Equal(t, originalLen, len(policy.AllowedHosts),
		"adding an existing host must not create duplicates")
}

// TestRemoveAllowedHost verifies removing a host from the allowlist.
func TestRemoveAllowedHost(t *testing.T) {	t.Parallel()

	policy := security.DefaultNetworkPolicy()
	removed := policy.RemoveAllowedHost("openrouter.ai")
	assert.True(t, removed, "RemoveAllowedHost must return true for existing host")
	assert.False(t, policy.IsHostAllowed("openrouter.ai"),
		"removed host must no longer be allowed")
}

// TestRemoveAllowedHost_NonExistent verifies removing a non-existent host.
func TestRemoveAllowedHost_NonExistent(t *testing.T) {	t.Parallel()

	policy := security.DefaultNetworkPolicy()
	removed := policy.RemoveAllowedHost("never-existed.example.com")
	assert.False(t, removed,
		"RemoveAllowedHost must return false for non-existent host")
}

// TestRemoveBlockedHost verifies removing a host from the blocklist.
func TestRemoveBlockedHost(t *testing.T) {	t.Parallel()

	policy := security.DefaultNetworkPolicy()
	policy.AddBlockedHost("temp-blocked.example.com")
	removed := policy.RemoveBlockedHost("temp-blocked.example.com")
	assert.True(t, removed, "RemoveBlockedHost must return true for existing blocked host")
	// After removal, the host should not be in the blocklist
	// (it won't be allowed either, since it's not in the allowlist)
	assert.False(t, policy.IsHostAllowed("temp-blocked.example.com"),
		"host not in allowlist should still be denied after unblocking")
}

// =============================================================================
// BOUNDARY PROTECTION TESTS
// =============================================================================

// TestNewBoundaryProtection_ReturnsNonNil verifies the constructor.
func TestNewBoundaryProtection_ReturnsNonNil(t *testing.T) {	t.Parallel()

	bp := security.NewBoundaryProtection()
	require.NotNil(t, bp, "NewBoundaryProtection must return non-nil")
}

// TestNewBoundaryProtection_DefaultEgressEnabled verifies egress filtering
// is enabled by default for IL5 compliance.
func TestNewBoundaryProtection_DefaultEgressEnabled(t *testing.T) {	t.Parallel()

	bp := security.NewBoundaryProtection()
	assert.True(t, bp.IsEgressEnforced(),
		"egress filtering must be enabled by default for IL5")
}

// TestBoundaryProtection_GetNetworkPolicy verifies policy retrieval.
func TestBoundaryProtection_GetNetworkPolicy(t *testing.T) {	t.Parallel()

	bp := security.NewBoundaryProtection()
	policy := bp.GetNetworkPolicy()
	require.NotNil(t, policy, "GetNetworkPolicy must return non-nil")
	assert.NotEmpty(t, policy.AllowedHosts,
		"policy must have allowed hosts")
	assert.Contains(t, policy.AllowedHosts, "localhost",
		"policy must include localhost in allowed hosts")
}

// TestBoundaryProtection_GetNetworkPolicy_DefaultDeny verifies the retrieved
// policy has default-deny posture.
func TestBoundaryProtection_GetNetworkPolicy_DefaultDeny(t *testing.T) {	t.Parallel()

	bp := security.NewBoundaryProtection()
	policy := bp.GetNetworkPolicy()
	require.NotNil(t, policy)
	assert.False(t, policy.DefaultAllow,
		"retrieved policy must have DefaultAllow=false for IL5")
}

// TestBoundaryProtection_GetStats verifies statistics reporting.
func TestBoundaryProtection_GetStats(t *testing.T) {	t.Parallel()

	bp := security.NewBoundaryProtection()
	stats := bp.GetStats()
	assert.True(t, stats.EgressEnabled,
		"egress must be enabled by default")
	assert.Greater(t, stats.AllowedHostsCount, 0,
		"should have allowed hosts in default policy")
	assert.Greater(t, stats.AllowedPortsCount, 0,
		"should have allowed ports in default policy")
	assert.Equal(t, 0, stats.ConnectionsLogged,
		"new boundary protection should have 0 connections logged")
	assert.Equal(t, 0, stats.ConnectionsBlocked,
		"new boundary protection should have 0 connections blocked")
}

// TestBoundaryProtection_GetAllowedHosts verifies the allowed hosts list.
func TestBoundaryProtection_GetAllowedHosts(t *testing.T) {	t.Parallel()

	bp := security.NewBoundaryProtection()
	hosts := bp.GetAllowedHosts()
	assert.NotEmpty(t, hosts, "allowed hosts list must not be empty")
	assert.Contains(t, hosts, "localhost",
		"allowed hosts must include localhost")
}

// TestBoundaryProtection_GetBlockedHosts_Empty verifies empty blocklist.
func TestBoundaryProtection_GetBlockedHosts_Empty(t *testing.T) {	t.Parallel()

	bp := security.NewBoundaryProtection()
	blocked := bp.GetBlockedHosts()
	assert.Empty(t, blocked,
		"new boundary protection should have no blocked hosts")
}

// TestBoundaryProtection_EnforceEgress verifies toggling egress filtering.
func TestBoundaryProtection_EnforceEgress(t *testing.T) {	t.Parallel()

	bp := security.NewBoundaryProtection()
	assert.True(t, bp.IsEgressEnforced(), "should start with egress enforced")

	bp.EnforceEgress(false)
	assert.False(t, bp.IsEgressEnforced(),
		"egress should be disabled after EnforceEgress(false)")

	bp.EnforceEgress(true)
	assert.True(t, bp.IsEgressEnforced(),
		"egress should be enabled after EnforceEgress(true)")
}

// =============================================================================
// TRANSPORT SECURITY TESTS
// =============================================================================

// TestNewTransportSecurity_ReturnsNonNil verifies the constructor.
func TestNewTransportSecurity_ReturnsNonNil(t *testing.T) {	t.Parallel()

	ts := security.NewTransportSecurity(security.WithoutEnforcement())
	require.NotNil(t, ts, "NewTransportSecurity must return non-nil")
}

// TestTransportSecurity_DefaultEnforceMode verifies enforce mode is on by default.
func TestTransportSecurity_DefaultEnforceMode(t *testing.T) {	t.Parallel()

	ts := security.NewTransportSecurity()
	assert.True(t, ts.IsEnforceMode(),
		"enforce mode must be enabled by default for IL5 SC-8 compliance")
}

// TestTransportSecurity_WithoutEnforcement verifies the disable option.
func TestTransportSecurity_WithoutEnforcement(t *testing.T) {	t.Parallel()

	ts := security.NewTransportSecurity(security.WithoutEnforcement())
	assert.False(t, ts.IsEnforceMode(),
		"enforce mode must be disabled when WithoutEnforcement() is used")
}

// TestTransportSecurity_GetTLSConfig verifies TLS configuration.
func TestTransportSecurity_GetTLSConfig(t *testing.T) {	t.Parallel()

	ts := security.NewTransportSecurity(security.WithoutEnforcement())
	tlsConfig := ts.GetTLSConfig()
	require.NotNil(t, tlsConfig, "GetTLSConfig must return non-nil")
	assert.Equal(t, uint16(0x0303), tlsConfig.MinVersion,
		"TLS min version must be TLS 1.2")
	assert.False(t, tlsConfig.InsecureSkipVerify,
		"InsecureSkipVerify must be false for security")
}

// TestTransportSecurity_GetSecureTransport verifies HTTP transport creation.
func TestTransportSecurity_GetSecureTransport(t *testing.T) {	t.Parallel()

	ts := security.NewTransportSecurity(security.WithoutEnforcement())
	transport := ts.GetSecureTransport()
	require.NotNil(t, transport, "GetSecureTransport must return non-nil")
	assert.True(t, transport.DisableCompression,
		"compression must be disabled to prevent CRIME attacks")
	assert.True(t, transport.ForceAttemptHTTP2,
		"HTTP/2 should be attempted")
}

// TestTransportSecurity_NoPinnedCertsByDefault verifies no certs are pinned initially.
func TestTransportSecurity_NoPinnedCertsByDefault(t *testing.T) {	t.Parallel()

	ts := security.NewTransportSecurity(security.WithoutEnforcement())
	pinned := ts.GetPinnedCertificates()
	assert.Empty(t, pinned,
		"new transport security should have no pinned certificates")
}
