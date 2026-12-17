// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package nodeconfig defines the on-disk schema for a Mycelium node's
// persistent configuration (hardware snapshot + tier + model recommendation
// + mesh + backend settings). The CLI writes this file during
// `mycelium-node init` and reads it during `mycelium-node start`.
//
// The file format is YAML for human-editability. The schema version is
// pinned in NodeConfig.SchemaVersion so future migrations have a hook.
package nodeconfig

import (
	"strings"
	"time"

	"github.com/jeranaias/mycelium/internal/architect"
	"github.com/jeranaias/mycelium/internal/hardware"
)

// CurrentSchemaVersion is the schema version this build of mycelium-node
// writes by default. Older configs can still be read; the loader will set
// this field on save.
const CurrentSchemaVersion = "1"

// NodeConfig is the top-level on-disk record. One file per node.
//
// Field naming convention: lowercase_with_underscores in both YAML and
// JSON, CamelCase in Go. All struct tags are explicit so renaming a Go
// field never breaks existing config files or API consumers.
type NodeConfig struct {
	// SchemaVersion is bumped when incompatible changes land. Loader uses
	// it to refuse / migrate older files.
	SchemaVersion string `yaml:"schema_version" json:"schema_version"`

	// NodeID is a stable identifier for this node within the mesh.
	// Auto-generated on first init (e.g. "node-x7k3a"). The user can
	// override; collision is the user's problem.
	NodeID string `yaml:"node_id" json:"node_id"`

	// DisplayName is a human-friendly label shown in dashboards (defaults
	// to the OS hostname).
	DisplayName string `yaml:"display_name,omitempty" json:"display_name,omitempty"`

	// CreatedAt records when init wrote this file. Useful when chasing
	// stale-config bugs.
	CreatedAt time.Time `yaml:"created_at" json:"created_at"`

	// UpdatedAt is bumped each time the loader saves the config.
	UpdatedAt time.Time `yaml:"updated_at,omitempty" json:"updated_at,omitempty"`

	// Tier is the architect.HardwareTier assigned at init time. Stored
	// rather than re-derived so the user can override (e.g. force a
	// Standard-tier node to advertise as Edge for testing).
	Tier architect.HardwareTier `yaml:"tier" json:"tier"`

	// Hardware is the detected hardware snapshot. Frozen at init time;
	// re-running `mycelium-node init` overwrites it.
	Hardware hardware.HardwareInfo `yaml:"hardware" json:"hardware"`

	// Model is the recommended-or-overridden model the node should serve.
	// Recommender supplies the initial value; user may edit.
	Model hardware.ModelRecommendation `yaml:"model" json:"model"`

	// Mesh holds peer-discovery and listen configuration.
	Mesh MeshConfig `yaml:"mesh" json:"mesh"`

	// Backend describes the local LLM backend the node forwards to.
	Backend BackendConfig `yaml:"backend" json:"backend"`

	// Safety holds classification + policy settings the safety gate
	// applies on every request.
	Safety SafetyConfig `yaml:"safety" json:"safety"`
}

// MeshConfig holds mesh-layer settings. Most fields have sane defaults;
// users only need to touch them on multi-NIC hosts or when bridging
// across networks via a coordination server (Phase B).
type MeshConfig struct {
	// ListenPort is the TCP port the mesh management API binds on.
	ListenPort int `yaml:"listen_port" json:"listen_port"`

	// AdvertiseAddr is the host:port other nodes should connect to. If
	// empty, the mesh layer auto-detects from outbound interface.
	AdvertiseAddr string `yaml:"advertise_addr,omitempty" json:"advertise_addr,omitempty"`

	// Bootstrap is a list of peer URLs to seed the DHT on first start.
	// Phase A leaves this empty (mDNS-only); Phase B adds bootstrap
	// peers from a seed file or DNS TXT record.
	Bootstrap []string `yaml:"bootstrap,omitempty" json:"bootstrap,omitempty"`

	// EnableMDNS toggles LAN discovery. Default true; turn off in
	// privacy-sensitive deployments where multicast is undesirable.
	EnableMDNS bool `yaml:"enable_mdns" json:"enable_mdns"`

	// EnableDHT toggles WAN peer discovery via the Kademlia DHT.
	// Default true.
	EnableDHT bool `yaml:"enable_dht" json:"enable_dht"`

	// Tactical enables DDIL (Disconnected/Degraded/Intermittent/Limited)
	// posture: mDNS off (no EM signature), DHT off (no internet
	// dependency), NAT discovery off (no STUN call). Peers are loaded
	// from a static manifest at PeerManifestPath, with cert
	// fingerprints pre-pinned. Required for SOF tactical deploys.
	Tactical bool `yaml:"tactical,omitempty" json:"tactical,omitempty"`

	// PeerManifestPath is the on-disk path to a YAML peer manifest used
	// in tactical mode. The manifest carries the team's authorized peers
	// + their cert fingerprints. Loaded at start; not auto-refreshed.
	PeerManifestPath string `yaml:"peer_manifest_path,omitempty" json:"peer_manifest_path,omitempty"`

	// MeshSecretPath is the on-disk path to the shared mesh HMAC secret
	// used to mint and verify invite tokens (see internal/mesh.InviteSigner).
	// Required for production / tactical posture; when unset, /mesh/peers
	// POST runs in legacy open-add mode.
	MeshSecretPath string `yaml:"mesh_secret_path,omitempty" json:"mesh_secret_path,omitempty"`

	// MeshID identifies this mesh for invite-token audience binding.
	// Defaults to NodeID when empty.
	MeshID string `yaml:"mesh_id,omitempty" json:"mesh_id,omitempty"`

	// TLSCertPath / TLSKeyPath are the on-disk paths for the node's
	// self-signed TLS cert + key. Auto-generated on first start when
	// the files do not exist. Empty paths disable TLS (legacy / dev).
	TLSCertPath string `yaml:"tls_cert_path,omitempty" json:"tls_cert_path,omitempty"`
	TLSKeyPath  string `yaml:"tls_key_path,omitempty"  json:"tls_key_path,omitempty"`
}

// BackendConfig describes how this node serves inference. The mesh layer
// forwards requests to this backend; if no backend is reachable, the node
// becomes a pure forwarder for other peers.
type BackendConfig struct {
	// Type selects the backend adapter. Supported in Phase A:
	// "openai-compat" (LM Studio, llama-server, vLLM, etc.) and "ollama".
	Type string `yaml:"type" json:"type"`

	// URL is the base URL of the backend (e.g. "http://localhost:8080"
	// for llama-server, "http://localhost:1234" for LM Studio,
	// "http://localhost:11434" for Ollama).
	URL string `yaml:"url" json:"url"`

	// Model is the model name as the backend knows it. For Ollama this
	// is the tag (e.g. "gemma3:27b"); for OpenAI-compat backends this
	// goes into the request body's "model" field.
	Model string `yaml:"model" json:"model"`

	// APIKey is sent as the Authorization bearer token for backends that
	// require it (vLLM with auth enabled, hosted endpoints). Optional.
	// Always omitted from JSON output (the /v1/node handler redacts it).
	APIKey string `yaml:"api_key,omitempty" json:"-"`

	// TimeoutSeconds bounds backend round-trips. Default 600 (long
	// generation budgets like 200k context refusal-mode prompts).
	TimeoutSeconds int `yaml:"timeout_seconds" json:"timeout_seconds"`
}

// SafetyConfig holds the always-on safety + governance settings.
type SafetyConfig struct {
	// Classification is the ceiling this node is rated for. Requests
	// classified above this are refused.
	// Allowed values: UNCLASS, CUI, SECRET, TS, TS/SCI.
	Classification string `yaml:"classification" json:"classification"`

	// EnforcementMode is "enforce" (block on violations), "warn" (log
	// and allow), or "audit" (silent log only). Default "enforce".
	EnforcementMode string `yaml:"enforcement_mode" json:"enforcement_mode"`

	// EnableRateLimit toggles the per-caller token-bucket. Default true.
	EnableRateLimit bool `yaml:"enable_rate_limit" json:"enable_rate_limit"`

	// EnablePromptInjection toggles the injection detector. Default true.
	EnablePromptInjection bool `yaml:"enable_prompt_injection" json:"enable_prompt_injection"`
}

// Default returns a NodeConfig with sensible defaults populated from the
// supplied hardware snapshot. The caller still needs to set NodeID,
// DisplayName, and CreatedAt; loader.Save handles the timestamps.
func Default(info hardware.HardwareInfo) NodeConfig {
	tier := hardware.AssignTier(info)
	model := hardware.RecommendModel(tier, info)
	return NodeConfig{
		SchemaVersion: CurrentSchemaVersion,
		Tier:          tier,
		Hardware:      info,
		Model:         model,
		Mesh: MeshConfig{
			ListenPort: 8092,
			EnableMDNS: true,
			EnableDHT:  true,
		},
		Backend: BackendConfig{
			Type:           defaultBackendType(model),
			URL:            defaultBackendURL(model),
			Model:          model.Model,
			TimeoutSeconds: 600,
		},
		Safety: SafetyConfig{
			Classification:        "UNCLASS",
			EnforcementMode:       "enforce",
			EnableRateLimit:       true,
			EnablePromptInjection: true,
		},
	}
}

// defaultBackendType picks the backend kind that pairs naturally with
// the recommendation. AMD recommendations come with llama.cpp args, so
// default to openai-compat (which llama-server speaks). NVIDIA Fortress
// recommendations come with vLLM args.
func defaultBackendType(_ hardware.ModelRecommendation) string {
	return "openai-compat"
}

// defaultBackendURL picks a sensible local URL based on the chosen
// backend conventions. We default to llama-server's :8080 since that's
// the most common local OpenAI-compat endpoint.
func defaultBackendURL(model hardware.ModelRecommendation) string {
	if strings.Contains(strings.ToLower(model.LlamaServerArgs), "llama") {
		return "http://localhost:8080"
	}
	return "http://localhost:8080"
}

// Validate sanity-checks a loaded config and returns the first error
// found. Used by `mycelium-node start` before booting the mesh.
func (c NodeConfig) Validate() error {
	if c.SchemaVersion == "" {
		return errInvalidConfig("schema_version is required")
	}
	if c.NodeID == "" {
		return errInvalidConfig("node_id is required")
	}
	if c.Tier == "" {
		return errInvalidConfig("tier is required")
	}
	if c.Mesh.ListenPort <= 0 || c.Mesh.ListenPort > 65535 {
		return errInvalidConfigf("mesh.listen_port out of range: %d", c.Mesh.ListenPort)
	}
	if c.Backend.Type == "" {
		return errInvalidConfig("backend.type is required (openai-compat | ollama)")
	}
	switch c.Backend.Type {
	case "openai-compat", "ollama":
		// ok
	default:
		return errInvalidConfigf("backend.type %q is not supported", c.Backend.Type)
	}
	if c.Backend.URL == "" {
		return errInvalidConfig("backend.url is required")
	}
	if c.Safety.EnforcementMode == "" {
		return errInvalidConfig("safety.enforcement_mode is required")
	}
	switch c.Safety.EnforcementMode {
	case "enforce", "warn", "audit":
		// ok
	default:
		return errInvalidConfigf("safety.enforcement_mode %q is not supported", c.Safety.EnforcementMode)
	}
	if !validClassification(c.Safety.Classification) {
		return errInvalidConfigf("safety.classification %q is not a valid level", c.Safety.Classification)
	}
	return nil
}

// validClassification mirrors the CIA-triad ladder used by the safety
// pillar. Only these strings are accepted (case-insensitive).
func validClassification(s string) bool {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "UNCLASS", "CUI", "SECRET", "TS", "TS/SCI":
		return true
	}
	return false
}
