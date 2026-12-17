// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeranaias/mycelium/internal/nodeconfig"
)

// silentSetupLogger returns a slog.Logger that drops output, used by
// every test to keep test runs quiet.
func silentSetupLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// withTempConfigDir overrides the env so nodeconfig.DefaultPath()
// resolves under a per-test temp directory. Returns the dir + a
// cleanup func.
func withTempConfigDir(t *testing.T) (string, func()) {
	t.Helper()
	dir := t.TempDir()
	prev, prevSet := os.LookupEnv("MYCELIUM_CONFIG")
	cfgPath := filepath.Join(dir, "node-config.yaml")
	t.Setenv("MYCELIUM_CONFIG", cfgPath)
	cleanup := func() {
		if prevSet {
			_ = os.Setenv("MYCELIUM_CONFIG", prev)
		} else {
			_ = os.Unsetenv("MYCELIUM_CONFIG")
		}
	}
	return dir, cleanup
}

func TestSetup_LoopbackGate_RejectsExternal(t *testing.T) {
	cfg := nodeconfig.NodeConfig{NodeID: "n", DisplayName: "d"}
	for _, h := range []http.HandlerFunc{
		buildSetupWizardHandler(),
		buildSetupStateHandler(cfg),
		buildSetupSecretHandler(silentSetupLogger()),
		buildSetupManifestHandler(silentSetupLogger()),
		buildSetupPreflightHandler(cfg),
		buildSetupFinishHandler(cfg),
	} {
		req := httptest.NewRequest("GET", "/setup", nil)
		req.RemoteAddr = "10.0.0.1:54321" // external
		rr := httptest.NewRecorder()
		h(rr, req)
		if rr.Code != http.StatusForbidden {
			t.Errorf("non-loopback request must be 403, got %d", rr.Code)
		}
	}
}

func TestSetup_LoopbackGate_AcceptsLocal(t *testing.T) {
	req := httptest.NewRequest("GET", "/setup", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	rr := httptest.NewRecorder()
	buildSetupWizardHandler()(rr, req)
	if rr.Code != http.StatusOK {
		t.Errorf("loopback request must be 200, got %d", rr.Code)
	}
	if !bytes.Contains(rr.Body.Bytes(), []byte("Mycelium Setup")) {
		t.Error("wizard HTML body missing expected content")
	}
}

func TestSetup_State_ReportsArtifactPresence(t *testing.T) {
	dir, cleanup := withTempConfigDir(t)
	defer cleanup()
	// Create a fake mesh secret so HasSecret should be true.
	if err := os.WriteFile(filepath.Join(dir, "mesh-secret"), []byte("x"), 0o400); err != nil {
		t.Fatal(err)
	}
	cfg := nodeconfig.NodeConfig{NodeID: "n", DisplayName: "d"}
	req := httptest.NewRequest("GET", "/setup/api/state", nil)
	req.RemoteAddr = "127.0.0.1:1"
	rr := httptest.NewRecorder()
	buildSetupStateHandler(cfg)(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body)
	}
	var view setupView
	if err := json.Unmarshal(rr.Body.Bytes(), &view); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !view.HasSecret {
		t.Error("expected HasSecret=true after writing fake secret")
	}
	if view.HasManifest {
		t.Error("expected HasManifest=false (none written)")
	}
}

func TestSetup_Identify_PersistsAndValidates(t *testing.T) {
	dir, cleanup := withTempConfigDir(t)
	defer cleanup()
	// Save a baseline config so Identify has something to layer on.
	cfg := nodeconfig.NodeConfig{
		SchemaVersion: nodeconfig.CurrentSchemaVersion,
		NodeID:        "node-x",
		Mesh:          nodeconfig.MeshConfig{ListenPort: 8092},
		Backend:       nodeconfig.BackendConfig{Type: "openai-compat", URL: "http://localhost:8080", TimeoutSeconds: 30},
		Safety:        nodeconfig.SafetyConfig{Classification: "UNCLASS", EnforcementMode: "enforce"},
	}
	cfgPath := filepath.Join(dir, "node-config.yaml")
	if err := nodeconfig.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}

	body, _ := json.Marshal(map[string]any{
		"display_name":   "tom-toughbook",
		"classification": "SECRET",
		"tactical":       true,
	})
	req := httptest.NewRequest("POST", "/setup/api/identify", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "127.0.0.1:1"
	rr := httptest.NewRecorder()
	buildSetupIdentifyHandler(cfg, cfgPath, silentSetupLogger())(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body)
	}
	saved, err := nodeconfig.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if saved.DisplayName != "tom-toughbook" {
		t.Errorf("display_name=%q want tom-toughbook", saved.DisplayName)
	}
	if saved.Safety.Classification != "SECRET" {
		t.Errorf("classification=%q want SECRET", saved.Safety.Classification)
	}
	if !saved.Mesh.Tactical {
		t.Error("Tactical should be true after identify")
	}
	if saved.Mesh.EnableMDNS {
		t.Error("Tactical=true should force EnableMDNS=false")
	}
}

func TestSetup_Identify_RequiresDisplayName(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "node-config.yaml")
	body := []byte(`{"classification":"UNCLASS","tactical":true}`)
	req := httptest.NewRequest("POST", "/setup/api/identify", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "127.0.0.1:1"
	rr := httptest.NewRecorder()
	buildSetupIdentifyHandler(nodeconfig.NodeConfig{}, cfgPath, silentSetupLogger())(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Errorf("expected 400 for missing display_name, got %d", rr.Code)
	}
}

func TestSetup_Secret_AcceptsRawBody(t *testing.T) {
	dir, cleanup := withTempConfigDir(t)
	defer cleanup()
	body := bytes.Repeat([]byte("A"), 64) // 64 bytes >= 32 minimum
	req := httptest.NewRequest("POST", "/setup/api/secret", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/octet-stream")
	req.RemoteAddr = "127.0.0.1:1"
	rr := httptest.NewRecorder()
	buildSetupSecretHandler(silentSetupLogger())(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body)
	}
	saved, err := os.ReadFile(filepath.Join(dir, "mesh-secret"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(saved, body) {
		t.Error("saved bytes do not match uploaded")
	}
}

func TestSetup_Secret_RejectsTooShort(t *testing.T) {
	_, cleanup := withTempConfigDir(t)
	defer cleanup()
	body := []byte("short") // 5 bytes < 32
	req := httptest.NewRequest("POST", "/setup/api/secret", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/octet-stream")
	req.RemoteAddr = "127.0.0.1:1"
	rr := httptest.NewRecorder()
	buildSetupSecretHandler(silentSetupLogger())(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Errorf("expected 400 for short secret, got %d", rr.Code)
	}
}

func TestSetup_Secret_AcceptsMultipart(t *testing.T) {
	dir, cleanup := withTempConfigDir(t)
	defer cleanup()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, err := mw.CreateFormFile("secret", "mesh-secret")
	if err != nil {
		t.Fatal(err)
	}
	body := bytes.Repeat([]byte("B"), 64)
	_, _ = part.Write(body)
	mw.Close()

	req := httptest.NewRequest("POST", "/setup/api/secret", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.RemoteAddr = "127.0.0.1:1"
	rr := httptest.NewRecorder()
	buildSetupSecretHandler(silentSetupLogger())(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body)
	}
	saved, err := os.ReadFile(filepath.Join(dir, "mesh-secret"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(saved, body) {
		t.Error("multipart upload bytes do not match")
	}
}

func TestSetup_Manifest_AcceptsValidYAML(t *testing.T) {
	dir, cleanup := withTempConfigDir(t)
	defer cleanup()
	manifest := `mesh_id: alpha-team
peers:
  - node_id: tom-toughbook
    address: https://10.0.0.1:8443
    cert_fingerprint: abc123
`
	req := httptest.NewRequest("POST", "/setup/api/manifest", strings.NewReader(manifest))
	req.Header.Set("Content-Type", "application/x-yaml")
	req.RemoteAddr = "127.0.0.1:1"
	rr := httptest.NewRecorder()
	buildSetupManifestHandler(silentSetupLogger())(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body)
	}
	if _, err := os.Stat(filepath.Join(dir, "peers.yaml")); err != nil {
		t.Errorf("manifest not written: %v", err)
	}
}

func TestSetup_Manifest_RejectsGarbage(t *testing.T) {
	_, cleanup := withTempConfigDir(t)
	defer cleanup()
	garbage := "this is not yaml at all"
	req := httptest.NewRequest("POST", "/setup/api/manifest", strings.NewReader(garbage))
	req.Header.Set("Content-Type", "application/x-yaml")
	req.RemoteAddr = "127.0.0.1:1"
	rr := httptest.NewRecorder()
	buildSetupManifestHandler(silentSetupLogger())(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Errorf("expected 400 for garbage manifest, got %d", rr.Code)
	}
}

func TestSetup_Preflight_ReportsReady(t *testing.T) {
	dir, cleanup := withTempConfigDir(t)
	defer cleanup()
	_ = os.WriteFile(filepath.Join(dir, "mesh-secret"), []byte("x"), 0o400)
	_ = os.MkdirAll(filepath.Join(dir, "tls"), 0o700)
	_ = os.WriteFile(filepath.Join(dir, "tls", "cert.pem"), []byte("CERT"), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "peers.yaml"), []byte("peers:\n  - node_id: x\n"), 0o600)

	cfg := nodeconfig.NodeConfig{
		NodeID:      "n", DisplayName: "d",
		Mesh:        nodeconfig.MeshConfig{Tactical: true},
		Backend:     nodeconfig.BackendConfig{URL: "http://localhost:8080"},
	}
	req := httptest.NewRequest("GET", "/setup/api/preflight", nil)
	req.RemoteAddr = "127.0.0.1:1"
	rr := httptest.NewRecorder()
	buildSetupPreflightHandler(cfg)(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d", rr.Code)
	}
	var got struct {
		Passed int `json:"passed"`
		Total  int `json:"total"`
		Ready  bool `json:"ready"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.Ready {
		t.Errorf("expected ready=true, got passed=%d/%d body=%s", got.Passed, got.Total, rr.Body)
	}
}

func TestSetup_Preflight_ReportsMissing(t *testing.T) {
	_, cleanup := withTempConfigDir(t)
	defer cleanup()
	cfg := nodeconfig.NodeConfig{
		NodeID:      "n", DisplayName: "d",
		Mesh:        nodeconfig.MeshConfig{Tactical: true},
		Backend:     nodeconfig.BackendConfig{URL: "http://localhost:8080"},
	}
	req := httptest.NewRequest("GET", "/setup/api/preflight", nil)
	req.RemoteAddr = "127.0.0.1:1"
	rr := httptest.NewRecorder()
	buildSetupPreflightHandler(cfg)(rr, req)
	var got struct {
		Ready bool `json:"ready"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &got)
	if got.Ready {
		t.Errorf("expected ready=false when secret/manifest missing")
	}
}

func TestSetup_Finish_ReturnsCompleteAndNextSteps(t *testing.T) {
	cfg := nodeconfig.NodeConfig{NodeID: "n", DisplayName: "d"}
	req := httptest.NewRequest("POST", "/setup/api/finish", nil)
	req.RemoteAddr = "127.0.0.1:1"
	rr := httptest.NewRecorder()
	buildSetupFinishHandler(cfg)(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d", rr.Code)
	}
	var got struct {
		Status    string `json:"status"`
		NextSteps string `json:"next_steps"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &got)
	if got.Status != "complete" {
		t.Errorf("status=%q want complete", got.Status)
	}
	if got.NextSteps == "" {
		t.Error("next_steps should be non-empty")
	}
}

func TestSetup_LooksLikeManifest(t *testing.T) {
	cases := map[string]bool{
		"":                                              false,
		"random":                                        false,
		"peers:\n  - node_id: x\n":                      true,
		"mesh_id: m\npeers:\n  - node_id: x\n":          true,
		"peers: []\n":                                   false, // missing node_id
		"node_id: x\n":                                  false, // missing peers:
	}
	for input, want := range cases {
		got := looksLikeManifest([]byte(input))
		if got != want {
			t.Errorf("looksLikeManifest(%q)=%v want %v", input, got, want)
		}
	}
}

func TestSetup_ResolvesConfigPath(t *testing.T) {
	if got := resolveSetupConfigPath("/explicit/path.yaml"); got != "/explicit/path.yaml" {
		t.Errorf("got %q, want explicit path", got)
	}
	if got := resolveSetupConfigPath(""); got == "" {
		t.Error("empty resolves should fall back to nodeconfig.DefaultPath, got empty")
	}
}

// TestSetup_FullFlowEndToEnd walks all four wizard steps in order
// against a single per-test config dir, exactly as the browser would.
// This is the integration check that catches schema-load/save round
// trip bugs without spinning up a real listener.
func TestSetup_FullFlowEndToEnd(t *testing.T) {
	dir, cleanup := withTempConfigDir(t)
	defer cleanup()
	cfgPath := filepath.Join(dir, "node-config.yaml")

	// Baseline config so Identify has something to load.
	if err := nodeconfig.Save(cfgPath, nodeconfig.NodeConfig{
		SchemaVersion: nodeconfig.CurrentSchemaVersion,
		NodeID:        "node-id",
		Mesh:          nodeconfig.MeshConfig{ListenPort: 8092},
		Backend:       nodeconfig.BackendConfig{Type: "openai-compat", URL: "http://localhost:8080", TimeoutSeconds: 30},
		Safety:        nodeconfig.SafetyConfig{Classification: "UNCLASS", EnforcementMode: "enforce"},
	}); err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	cfg, _ := nodeconfig.Load(cfgPath)
	logger := silentSetupLogger()
	mux.HandleFunc("POST /setup/api/identify", buildSetupIdentifyHandler(cfg, cfgPath, logger))
	mux.HandleFunc("POST /setup/api/secret", buildSetupSecretHandler(logger))
	mux.HandleFunc("POST /setup/api/manifest", buildSetupManifestHandler(logger))
	mux.HandleFunc("GET /setup/api/preflight", func(w http.ResponseWriter, r *http.Request) {
		// Re-read config so preflight sees the latest tactical flag.
		cur, _ := nodeconfig.Load(cfgPath)
		buildSetupPreflightHandler(cur)(w, r)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	post := func(path, ctype string, body []byte) *http.Response {
		req, _ := http.NewRequestWithContext(context.Background(), "POST", srv.URL+path, bytes.NewReader(body))
		req.Header.Set("Content-Type", ctype)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		return resp
	}

	// Step 1: identify
	r := post("/setup/api/identify", "application/json",
		[]byte(`{"display_name":"tom","classification":"UNCLASS","tactical":true}`))
	if r.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(r.Body)
		t.Fatalf("identify: %d body=%s", r.StatusCode, body)
	}
	r.Body.Close()

	// Step 2: secret
	r = post("/setup/api/secret", "application/octet-stream", bytes.Repeat([]byte("S"), 64))
	if r.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(r.Body)
		t.Fatalf("secret: %d body=%s", r.StatusCode, body)
	}
	r.Body.Close()

	// Step 3: manifest
	r = post("/setup/api/manifest", "application/x-yaml",
		[]byte("mesh_id: alpha\npeers:\n  - node_id: tom\n    address: https://10.0.0.1:8443\n    cert_fingerprint: abc\n"))
	if r.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(r.Body)
		t.Fatalf("manifest: %d body=%s", r.StatusCode, body)
	}
	r.Body.Close()

	// Step 4: preflight reads everything back.
	r2, err := http.Get(srv.URL + "/setup/api/preflight")
	if err != nil {
		t.Fatal(err)
	}
	defer r2.Body.Close()
	body, _ := io.ReadAll(r2.Body)
	if !strings.Contains(string(body), `"ready":true`) {
		t.Errorf("preflight not ready after full flow: %s", body)
	}
}
