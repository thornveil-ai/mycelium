// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeranaias/mycelium/internal/architect"
	"github.com/jeranaias/mycelium/internal/hardware"
	"github.com/jeranaias/mycelium/internal/nodeconfig"
)

func TestDetectVisitingOS(t *testing.T) {
	cases := map[string]string{
		"":                                                "",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64)":       "windows",
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)": "darwin",
		"Mozilla/5.0 (X11; Linux x86_64)":                 "linux",
		"Mozilla/5.0 (Linux; Android 14)":                 "linux",
		"curl/8.4.0":                                      "",
	}
	for ua, want := range cases {
		if got := detectVisitingOS(ua); got != want {
			t.Errorf("UA=%q got %q want %q", ua, got, want)
		}
	}
}

func sampleCfg(t *testing.T) nodeconfig.NodeConfig {
	t.Helper()
	return nodeconfig.NodeConfig{
		SchemaVersion: nodeconfig.CurrentSchemaVersion,
		NodeID:        "node-test1",
		DisplayName:   "test-host",
		Tier:          architect.TierEdge,
		Hardware: hardware.HardwareInfo{
			OS: hardware.OSInfo{Family: "linux", Arch: "amd64"},
		},
		Mesh: nodeconfig.MeshConfig{ListenPort: 8092, EnableMDNS: true, EnableDHT: true},
		Backend: nodeconfig.BackendConfig{
			Type: "openai-compat", URL: "http://localhost:8080",
			Model: "test/model", TimeoutSeconds: 60,
		},
		Safety: nodeconfig.SafetyConfig{
			Classification: "UNCLASS", EnforcementMode: "enforce",
		},
	}
}

func TestListDownloads_Allowlist(t *testing.T) {
	dir := t.TempDir()
	// Stage a mix: allowed + disallowed files.
	for _, name := range []string{
		"Mycelium-Setup.exe",
		"mycelium-node-linux-amd64",
		"mycelium-node-darwin-arm64",
		"random-file.txt",   // should be skipped (not in allowlist)
		"mycelium-tray.exe", // not in allowlist either
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatalf("setup %s: %v", name, err)
		}
	}

	got := listDownloads(dir, "windows", "1.2.3.4:8092")
	if len(got) != 3 {
		t.Fatalf("expected 3 allowed downloads, got %d: %+v", len(got), got)
	}

	// First entry should be Windows (recommended).
	if got[0].OS != "windows" {
		t.Errorf("first entry should be the recommended OS (windows), got %s", got[0].OS)
	}
	if !got[0].Recommended {
		t.Error("first entry should be marked Recommended")
	}

	// All URLs should carry the invite query param.
	for _, d := range got {
		if !strings.Contains(d.URL, "invite=1.2.3.4:8092") {
			t.Errorf("download URL missing invite param: %s", d.URL)
		}
	}
}

func TestListDownloads_NoDirReturnsNil(t *testing.T) {
	if got := listDownloads("", "windows", ""); got != nil {
		t.Errorf("empty dir should return nil, got %v", got)
	}
	if got := listDownloads("/nonexistent/path/12345", "windows", ""); got != nil {
		t.Errorf("missing dir should return nil, got %v", got)
	}
}

func TestWelcomeHandler_RendersTemplate(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "Mycelium-Setup.exe"), make([]byte, 1024*1024), 0o644)

	cfg := sampleCfg(t)
	h := buildWelcomeHandler(cfg, dir)

	req := httptest.NewRequest("GET", "/welcome?from=jesse-laptop&label=Jesse&addr=10.0.0.5:8092", nil)
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0)")
	rec := httptest.NewRecorder()
	h(rec, req)

	if rec.Code != 200 {
		t.Fatalf("status %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"Jesse",                      // inviter label
		"10.0.0.5:8092",              // inviter addr
		"Mycelium-Setup.exe",         // download filename
		"recommended for your OS",    // pill text on the windows row
		"join", "mesh", "Download",   // page chrome
	} {
		if !strings.Contains(body, want) {
			t.Errorf("welcome HTML missing %q\nbody[0:500]: %s", want, body[:min(500, len(body))])
		}
	}
}

func TestWelcomeHandler_NoDownloadsShowsEmptyState(t *testing.T) {
	cfg := sampleCfg(t)
	h := buildWelcomeHandler(cfg, t.TempDir()) // empty dir

	req := httptest.NewRequest("GET", "/welcome", nil)
	rec := httptest.NewRecorder()
	h(rec, req)

	if rec.Code != 200 {
		t.Fatalf("status %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "No installers staged") {
		t.Error("empty-state message not shown")
	}
}

func TestDownloadsHandler_AllowlistEnforced(t *testing.T) {
	dir := t.TempDir()
	allowed := filepath.Join(dir, "Mycelium-Setup.exe")
	_ = os.WriteFile(allowed, []byte("FAKE-INSTALLER"), 0o644)
	disallowed := filepath.Join(dir, "evil.bat")
	_ = os.WriteFile(disallowed, []byte("evil"), 0o644)

	h := buildDownloadsHandler(dir)

	// Allowed file: 200 + content.
	req := httptest.NewRequest("GET", "/downloads/Mycelium-Setup.exe", nil)
	rec := httptest.NewRecorder()
	h(rec, req)
	if rec.Code != 200 {
		t.Fatalf("allowed file: got status %d", rec.Code)
	}
	body, _ := io.ReadAll(rec.Body)
	if string(body) != "FAKE-INSTALLER" {
		t.Errorf("allowed file content mismatch: %q", string(body))
	}

	// Disallowed file: 404.
	req2 := httptest.NewRequest("GET", "/downloads/evil.bat", nil)
	rec2 := httptest.NewRecorder()
	h(rec2, req2)
	if rec2.Code != http.StatusNotFound {
		t.Errorf("disallowed file: got status %d, want 404", rec2.Code)
	}

	// Path-traversal attempts: 404.
	for _, badPath := range []string{
		"/downloads/../etc/passwd",
		"/downloads/sub/Mycelium-Setup.exe",
	} {
		req := httptest.NewRequest("GET", badPath, nil)
		rec := httptest.NewRecorder()
		h(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("path %s: got status %d, want 404", badPath, rec.Code)
		}
	}
}

func TestDownloadsHandler_MissingFile404(t *testing.T) {
	h := buildDownloadsHandler(t.TempDir())
	req := httptest.NewRequest("GET", "/downloads/Mycelium-Setup.exe", nil)
	rec := httptest.NewRecorder()
	h(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("missing file: got status %d, want 404", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "not staged on this node") {
		t.Errorf("missing-file response should explain: %s", rec.Body.String())
	}
}

func TestBestInviterAddr_FallsBackToLoopback(t *testing.T) {
	// Construct a config with no peer-discoverable address (the share
	// candidate function returns at least loopback in normal cases).
	cfg := sampleCfg(t)
	cfg.Mesh.ListenPort = 9999
	addr := bestInviterAddr(cfg)
	if addr == "" {
		t.Fatal("bestInviterAddr should never return empty")
	}
	if !strings.HasSuffix(addr, ":9999") {
		t.Errorf("bestInviterAddr should include configured port; got %s", addr)
	}
}

func TestResolveDownloadsDir_HonorsExplicit(t *testing.T) {
	if got := resolveDownloadsDir("/explicit/path"); got != "/explicit/path" {
		t.Errorf("explicit override ignored: %s", got)
	}
}

// min: local helper because Go 1.20 doesn't have a builtin (we have
// it in 1.21+, but explicit keeps tests portable).
func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func TestEmbedAndDecodeInviteRoundTrip(t *testing.T) {
	cases := []struct {
		name, addr string
	}{
		{"Mycelium-Setup.exe", "100.90.15.26:8092"},
		{"mycelium-node-linux-amd64", "192.168.1.42:8092"},
		{"Mycelium-Setup.exe", "host.example.com:443"},
	}
	for _, tc := range cases {
		embedded := embedInviteInFilename(tc.name, tc.addr)
		got := DecodeInviteFromFilename(embedded)
		if got != tc.addr {
			t.Errorf("round-trip lost address: name=%q addr=%q embedded=%q decoded=%q",
				tc.name, tc.addr, embedded, got)
		}
		// Encoded filename keeps the original extension so the OS still
		// treats Mycelium-Setup.exe variants as executables.
		if strings.HasSuffix(tc.name, ".exe") && !strings.HasSuffix(embedded, ".exe") {
			t.Errorf("encoded filename lost .exe extension: %q", embedded)
		}
	}
}

func TestDecodeInviteFromFilename_NoEmbeddedInvite(t *testing.T) {
	for _, name := range []string{
		"Mycelium-Setup.exe",
		"mycelium-node",
		"random-file.bin",
		"",
	} {
		if got := DecodeInviteFromFilename(name); got != "" {
			t.Errorf("DecodeInviteFromFilename(%q) = %q, want empty", name, got)
		}
	}
}
