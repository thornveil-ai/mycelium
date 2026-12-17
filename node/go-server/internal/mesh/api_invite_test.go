// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package mesh

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// startMeshAPI boots a Mesh with the given options, attaches it to a new
// httptest server, and returns the server + mesh + cleanup. Used by the
// invite-gate HTTP tests below.
func startMeshAPI(t *testing.T, cfg MeshConfig) (*httptest.Server, *Mesh) {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	m, err := New(ctx, cfg, logger)
	if err != nil {
		t.Fatalf("mesh.New: %v", err)
	}
	t.Cleanup(m.Stop)

	mux := http.NewServeMux()
	m.RegisterRoutes(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, m
}

func TestAPI_AddPeerRequiresInviteWhenSecretSet(t *testing.T) {
	secret := make([]byte, 32)
	_, _ = rand.Read(secret)

	cfg := DefaultConfig("node-host")
	cfg.InviteSecret = secret
	cfg.MeshID = "test-mesh"
	srv, _ := startMeshAPI(t, cfg)

	// 1. POST without any invite header -> 401
	body := []byte(`{"address":"127.0.0.1:9999"}`)
	resp, err := http.Post(srv.URL+"/mesh/peers", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("expected 401, got %d", resp.StatusCode)
	}
	if got := resp.Header.Get("WWW-Authenticate"); !strings.Contains(got, "MyceliumInvite") {
		t.Errorf("missing WWW-Authenticate challenge, got %q", got)
	}
}

func TestAPI_AddPeerAcceptsValidInvite(t *testing.T) {
	secret := make([]byte, 32)
	_, _ = rand.Read(secret)

	cfg := DefaultConfig("node-host")
	cfg.InviteSecret = secret
	cfg.MeshID = "test-mesh"
	srv, m := startMeshAPI(t, cfg)

	tok, err := m.Invites().Mint("admin-node", time.Hour, "")
	if err != nil {
		t.Fatalf("mint: %v", err)
	}

	body := []byte(`{"address":"127.0.0.1:9001"}`)
	req, _ := http.NewRequest("POST", srv.URL+"/mesh/peers", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Mycelium-Invite", tok)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusCreated {
		t.Errorf("expected 201, got %d body=%s", resp.StatusCode, respBody)
	}
}

func TestAPI_AddPeerAcceptsBearerInvite(t *testing.T) {
	secret := make([]byte, 32)
	_, _ = rand.Read(secret)

	cfg := DefaultConfig("node-host")
	cfg.InviteSecret = secret
	cfg.MeshID = "test-mesh"
	srv, m := startMeshAPI(t, cfg)

	tok, _ := m.Invites().Mint("admin-node", time.Hour, "")

	body := []byte(`{"address":"127.0.0.1:9002"}`)
	req, _ := http.NewRequest("POST", srv.URL+"/mesh/peers", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		t.Errorf("expected 201, got %d body=%s", resp.StatusCode, body)
	}
}

func TestAPI_AddPeerRejectsReplayedInvite(t *testing.T) {
	secret := make([]byte, 32)
	_, _ = rand.Read(secret)

	cfg := DefaultConfig("node-host")
	cfg.InviteSecret = secret
	cfg.MeshID = "test-mesh"
	srv, m := startMeshAPI(t, cfg)

	tok, _ := m.Invites().Mint("admin-node", time.Hour, "")

	post := func() *http.Response {
		body := []byte(`{"address":"127.0.0.1:9003"}`)
		req, _ := http.NewRequest("POST", srv.URL+"/mesh/peers", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Mycelium-Invite", tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST: %v", err)
		}
		return resp
	}

	first := post()
	first.Body.Close()
	if first.StatusCode != http.StatusCreated {
		t.Fatalf("first POST: expected 201, got %d", first.StatusCode)
	}

	second := post()
	defer second.Body.Close()
	if second.StatusCode != http.StatusUnauthorized {
		t.Errorf("replay: expected 401, got %d", second.StatusCode)
	}
	body, _ := io.ReadAll(second.Body)
	if !strings.Contains(string(body), "replay") {
		t.Errorf("expected replay reason in body, got %s", body)
	}
}

func TestAPI_AddPeerRejectsInviteFromDifferentMesh(t *testing.T) {
	// Two meshes, same shared HMAC secret (multi-tenant misconfig
	// scenario). Audience binding must catch the cross-mesh leak.
	secret := make([]byte, 32)
	_, _ = rand.Read(secret)

	cfgHost := DefaultConfig("node-host")
	cfgHost.InviteSecret = secret
	cfgHost.MeshID = "mesh-a"
	srvHost, _ := startMeshAPI(t, cfgHost)

	// Issuer is signing for a DIFFERENT mesh.
	otherSigner, _ := NewInviteSigner(InviteSignerOptions{
		Secret: secret,
		MeshID: "mesh-b",
	})
	tok, _ := otherSigner.Mint("admin-other", time.Hour, "mesh-b")

	body := []byte(`{"address":"127.0.0.1:9004"}`)
	req, _ := http.NewRequest("POST", srvHost.URL+"/mesh/peers", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Mycelium-Invite", tok)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("expected 401 for cross-mesh invite, got %d", resp.StatusCode)
	}
}

func TestAPI_AddPeerLegacyOpenAddWhenNoSecret(t *testing.T) {
	// Backwards compatibility: when InviteSecret is unset, /mesh/peers
	// POST works without a token. This preserves the lab/dev workflow.
	cfg := DefaultConfig("node-host")
	// no InviteSecret
	srv, _ := startMeshAPI(t, cfg)

	body := []byte(`{"address":"127.0.0.1:9005"}`)
	resp, err := http.Post(srv.URL+"/mesh/peers", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		t.Errorf("expected 201 in legacy mode, got %d body=%s", resp.StatusCode, body)
	}
}

func TestAPI_AddPeerRejectsMalformedJSONEvenWithValidInvite(t *testing.T) {
	secret := make([]byte, 32)
	_, _ = rand.Read(secret)

	cfg := DefaultConfig("node-host")
	cfg.InviteSecret = secret
	cfg.MeshID = "test-mesh"
	srv, m := startMeshAPI(t, cfg)

	tok, _ := m.Invites().Mint("admin-node", time.Hour, "")

	req, _ := http.NewRequest("POST", srv.URL+"/mesh/peers", bytes.NewReader([]byte("not-json")))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Mycelium-Invite", tok)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("expected 400 for malformed JSON, got %d", resp.StatusCode)
	}
}

// TestAPI_InviteJTIIsConsumedOnSuccess proves that on a successful add,
// the jti is recorded so a subsequent reuse of the same token is rejected
// even when posting a different address. Single-use is enforced at the
// token level, not the address level.
func TestAPI_InviteJTIIsConsumedOnSuccess(t *testing.T) {
	secret := make([]byte, 32)
	_, _ = rand.Read(secret)

	cfg := DefaultConfig("node-host")
	cfg.InviteSecret = secret
	cfg.MeshID = "test-mesh"
	srv, m := startMeshAPI(t, cfg)

	tok, _ := m.Invites().Mint("admin-node", time.Hour, "")

	post := func(addr string) int {
		body, _ := json.Marshal(map[string]string{"address": addr})
		req, _ := http.NewRequest("POST", srv.URL+"/mesh/peers", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Mycelium-Invite", tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST: %v", err)
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}

	if got := post("127.0.0.1:11111"); got != http.StatusCreated {
		t.Fatalf("first add: expected 201, got %d", got)
	}
	if got := post("127.0.0.1:22222"); got != http.StatusUnauthorized {
		t.Errorf("second add (different addr, same token): expected 401, got %d", got)
	}
}
