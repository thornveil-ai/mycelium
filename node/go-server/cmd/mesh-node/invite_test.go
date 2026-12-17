// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jeranaias/mycelium/internal/mesh"
	"github.com/jeranaias/mycelium/internal/nodeconfig"
)

func TestInvite_BuildOutputShape(t *testing.T) {
	cfg := nodeconfig.NodeConfig{
		NodeID: "node-x",
		Mesh:   nodeconfig.MeshConfig{ListenPort: 8092, MeshID: "alpha-team"},
	}
	out := buildInviteOutput("aGVsbG8.c2lnbg", cfg, time.Hour)
	if out.Token != "aGVsbG8.c2lnbg" {
		t.Errorf("token=%q", out.Token)
	}
	if out.Audience != "alpha-team" {
		t.Errorf("audience=%q want alpha-team", out.Audience)
	}
	if out.Issuer != "node-x" {
		t.Errorf("issuer=%q want node-x", out.Issuer)
	}
	if !strings.HasPrefix(out.URL, "mycelium://") {
		t.Errorf("URL must use mycelium:// scheme, got %q", out.URL)
	}
	if !strings.Contains(out.URL, "token=") {
		t.Errorf("URL missing token query: %q", out.URL)
	}
	if len(out.Words) != 5 {
		t.Errorf("words=%d want 5", len(out.Words))
	}
	now := time.Now()
	if out.ExpiresAt.Before(now) || out.ExpiresAt.After(now.Add(2*time.Hour)) {
		t.Errorf("expires_at=%v outside 1h window from now", out.ExpiresAt)
	}
}

func TestInvite_AudienceFallsBackToNodeID(t *testing.T) {
	cfg := nodeconfig.NodeConfig{NodeID: "lonely-node", Mesh: nodeconfig.MeshConfig{ListenPort: 8092}}
	out := buildInviteOutput("t.s", cfg, time.Hour)
	if out.Audience != "lonely-node" {
		t.Errorf("expected fallback to NodeID, got %q", out.Audience)
	}
}

func TestInvite_URLParseable(t *testing.T) {
	cfg := nodeconfig.NodeConfig{NodeID: "node-x", Mesh: nodeconfig.MeshConfig{ListenPort: 8092}}
	out := buildInviteOutput("aGVsbG8.c2lnbg", cfg, time.Hour)
	u, err := url.Parse(out.URL)
	if err != nil {
		t.Fatalf("URL not parseable: %v", err)
	}
	if u.Scheme != "mycelium" {
		t.Errorf("scheme=%q want mycelium", u.Scheme)
	}
	if u.Path != "/join" {
		t.Errorf("path=%q want /join", u.Path)
	}
	q := u.Query()
	if got := q.Get("token"); got != "aGVsbG8.c2lnbg" {
		t.Errorf("token query=%q want aGVsbG8.c2lnbg", got)
	}
}

// --- Issue handler tests ---

func TestIssueInvite_LoopbackOnly(t *testing.T) {
	cfg := newTestCfgForInvite(t)
	req := httptest.NewRequest("POST", "/dashboard/api/invite", strings.NewReader("{}"))
	req.RemoteAddr = "10.0.0.1:1"
	rr := httptest.NewRecorder()
	buildIssueInviteHandler(cfg, nil)(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Errorf("expected 403 for non-loopback, got %d", rr.Code)
	}
}

func TestIssueInvite_RequiresPOST(t *testing.T) {
	cfg := newTestCfgForInvite(t)
	req := httptest.NewRequest("GET", "/dashboard/api/invite", nil)
	req.RemoteAddr = "127.0.0.1:1"
	rr := httptest.NewRecorder()
	buildIssueInviteHandler(cfg, nil)(rr, req)
	if rr.Code != http.StatusMethodNotAllowed {
		t.Errorf("expected 405, got %d", rr.Code)
	}
}

func TestIssueInvite_LegacyPathAutoCreatesSecret(t *testing.T) {
	cfg := newTestCfgForInvite(t)
	// No mesh + no existing secret -> handler should auto-create one.
	body := bytes.NewReader([]byte(`{"ttl_seconds":1800}`))
	req := httptest.NewRequest("POST", "/dashboard/api/invite", body)
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "127.0.0.1:1"
	rr := httptest.NewRecorder()
	buildIssueInviteHandler(cfg, nil)(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body)
	}
	var resp issueInviteResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Token == "" {
		t.Error("token empty")
	}
	if !strings.HasPrefix(resp.URL, "mycelium://") {
		t.Errorf("URL=%q", resp.URL)
	}
	if !strings.HasPrefix(resp.QRPNGB64, "data:image/png;base64,") {
		t.Errorf("QR PNG missing data URI prefix")
	}
	if len(resp.Words) != 5 {
		t.Errorf("words=%d want 5", len(resp.Words))
	}
	// Sanity-check TTL got applied.
	delta := time.Until(resp.ExpiresAt)
	if delta < 25*time.Minute || delta > 31*time.Minute {
		t.Errorf("expires_at=%v not ~30 min from now (got %v delta)", resp.ExpiresAt, delta)
	}
	// Verify the secret file got created.
	secretPath := filepath.Join(cfg.Mesh.MeshSecretPath)
	if _, err := os.Stat(secretPath); err != nil {
		t.Errorf("secret file not created: %v", err)
	}
}

func TestIssueInvite_UsesLiveSignerWhenMeshHasOne(t *testing.T) {
	// Build a real mesh.Mesh with an InviteSecret so the handler uses
	// its signer (which tracks JTI). Then issue an invite + verify
	// against the same signer — must succeed; reuse must fail (replay).
	secret := make([]byte, 32)
	_, _ = rand.Read(secret)

	mcfg := mesh.DefaultConfig("node-test")
	mcfg.InviteSecret = secret
	mcfg.MeshID = "test-mesh"

	logger := silentSetupLogger()
	m, err := mesh.New(t.Context(), mcfg, logger)
	if err != nil {
		t.Fatalf("mesh.New: %v", err)
	}
	defer m.Stop()

	cfg := newTestCfgForInvite(t)
	cfg.NodeID = "node-test"
	cfg.Mesh.MeshID = "test-mesh"

	req := httptest.NewRequest("POST", "/dashboard/api/invite",
		bytes.NewReader([]byte(`{"ttl_seconds":600}`)))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "127.0.0.1:1"
	rr := httptest.NewRecorder()
	buildIssueInviteHandler(cfg, m)(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body)
	}
	var resp issueInviteResponse
	_ = json.Unmarshal(rr.Body.Bytes(), &resp)

	// First Verify against the live signer must pass.
	if _, err := m.Invites().Verify(resp.Token); err != nil {
		t.Errorf("first verify against live signer: %v", err)
	}
	// Replay must fail.
	if _, err := m.Invites().Verify(resp.Token); err == nil {
		t.Error("replay against live signer should fail")
	}
}

func TestAddDevicePage_LoopbackOnly(t *testing.T) {
	req := httptest.NewRequest("GET", "/dashboard/add-device", nil)
	req.RemoteAddr = "10.0.0.1:1"
	rr := httptest.NewRecorder()
	buildAddDeviceHandler()(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Errorf("expected 403, got %d", rr.Code)
	}
}

func TestAddDevicePage_ServesHTML(t *testing.T) {
	req := httptest.NewRequest("GET", "/dashboard/add-device", nil)
	req.RemoteAddr = "127.0.0.1:1"
	rr := httptest.NewRecorder()
	buildAddDeviceHandler()(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d", rr.Code)
	}
	body := rr.Body.String()
	for _, want := range []string{"Add Teammate", "5-word phrase", "Issue Invite", "/dashboard/api/invite"} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
}

func TestStripBOM(t *testing.T) {
	bom := []byte{0xef, 0xbb, 0xbf, 'h', 'i'}
	if got := stripBOM(bom); string(got) != "hi" {
		t.Errorf("got %q want hi", got)
	}
	if got := stripBOM([]byte("hi")); string(got) != "hi" {
		t.Errorf("non-BOM input mutated: %q", got)
	}
}

// newTestCfgForInvite builds a NodeConfig pointing at a per-test
// temp directory for the auto-created mesh-secret file. The path is
// stored back into MeshSecretPath so the test can re-find it.
func newTestCfgForInvite(t *testing.T) nodeconfig.NodeConfig {
	t.Helper()
	dir := t.TempDir()
	return nodeconfig.NodeConfig{
		NodeID: "node-x",
		Mesh: nodeconfig.MeshConfig{
			ListenPort:     8092,
			MeshID:         "test-mesh",
			MeshSecretPath: filepath.Join(dir, "mesh-secret"),
		},
	}
}
