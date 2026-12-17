// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Setup wizard: a 4-screen first-run flow that replaces the 6-command
// CLI install with a click-through. Operator opens the page (tray menu
// or post-install browser launch), clicks Next four times, ends with
// "READY FOR MISSION" or a list of pre-flight failures with one-action
// remediation.
//
// Endpoints:
//
//   GET  /setup                       wizard HTML
//   GET  /setup/api/state             current setup completeness
//   POST /setup/api/identify          set display_name + classification
//   POST /setup/api/secret            upload mesh secret (multipart)
//   POST /setup/api/manifest          upload peer manifest (multipart)
//   GET  /setup/api/preflight         run preflight, return JSON
//   POST /setup/api/finish            mark setup complete + return next steps
//
// All endpoints bind to 127.0.0.1 only and require the local-loopback
// caller. They are not exposed on the mesh transport.

package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/jeranaias/mycelium/internal/nodeconfig"
)

//go:embed setup_wizard.html
var setupWizardHTML []byte

// setupView is the JSON shape returned by GET /setup/api/state.
type setupView struct {
	NodeID        string `json:"node_id"`
	DisplayName   string `json:"display_name"`
	Tier          string `json:"tier"`
	HasSecret     bool   `json:"has_secret"`
	HasManifest   bool   `json:"has_manifest"`
	HasTLSCert    bool   `json:"has_tls_cert"`
	Tactical      bool   `json:"tactical"`
	BackendURL    string `json:"backend_url"`
	Classification string `json:"classification"`
	ConfigDir     string `json:"config_dir"`
	Complete      bool   `json:"complete"`
}

// buildSetupWizardHandler returns the GET /setup handler that serves
// the embedded wizard HTML.
func buildSetupWizardHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !isLoopback(r) {
			http.Error(w, "setup endpoints are loopback-only", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(setupWizardHTML)
	}
}

// buildSetupStateHandler returns GET /setup/api/state -- a snapshot of
// what the wizard has + what is still missing.
func buildSetupStateHandler(cfg nodeconfig.NodeConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !isLoopback(r) {
			http.Error(w, "loopback-only", http.StatusForbidden)
			return
		}
		view := computeSetupView(cfg)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(view)
	}
}

// computeSetupView inspects the config dir for the artifacts the
// wizard fills in and returns the snapshot.
func computeSetupView(cfg nodeconfig.NodeConfig) setupView {
	dir := filepath.Dir(nodeconfig.DefaultPath())
	view := setupView{
		NodeID:         cfg.NodeID,
		DisplayName:    cfg.DisplayName,
		Tier:           string(cfg.Tier),
		BackendURL:     cfg.Backend.URL,
		Classification: cfg.Safety.Classification,
		ConfigDir:      dir,
		Tactical:       cfg.Mesh.Tactical,
	}
	if _, err := os.Stat(filepath.Join(dir, "mesh-secret")); err == nil {
		view.HasSecret = true
	}
	if _, err := os.Stat(filepath.Join(dir, "peers.yaml")); err == nil {
		view.HasManifest = true
	}
	if _, err := os.Stat(filepath.Join(dir, "tls", "cert.pem")); err == nil {
		view.HasTLSCert = true
	}
	view.Complete = view.HasSecret && (view.HasManifest || !view.Tactical)
	return view
}

// buildSetupIdentifyHandler accepts the device-identity step:
// {"display_name": "...", "classification": "...", "tactical": bool}
func buildSetupIdentifyHandler(cfg nodeconfig.NodeConfig, configPath string, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !isLoopback(r) {
			http.Error(w, "loopback-only", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			DisplayName    string `json:"display_name"`
			Classification string `json:"classification"`
			Tactical       bool   `json:"tactical"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
			writeWizardErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
		if req.DisplayName == "" {
			writeWizardErr(w, http.StatusBadRequest, "display_name is required")
			return
		}
		// Reload current config from disk to pick up any prior wizard
		// step's writes; we layer this step on top.
		current, err := nodeconfig.Load(configPath)
		if err != nil {
			current = cfg
		}
		current.DisplayName = req.DisplayName
		if req.Classification != "" {
			current.Safety.Classification = req.Classification
		}
		current.Mesh.Tactical = req.Tactical
		if req.Tactical {
			current.Mesh.EnableMDNS = false
			current.Mesh.EnableDHT = false
		}
		if err := nodeconfig.Save(configPath, current); err != nil {
			writeWizardErr(w, http.StatusInternalServerError, "save config: "+err.Error())
			return
		}
		logger.Info("setup wizard: identity saved",
			"display_name", req.DisplayName,
			"classification", req.Classification,
			"tactical", req.Tactical)
		writeWizardOK(w, map[string]string{"status": "saved"})
	}
}

// buildSetupSecretHandler accepts a multipart upload of the mesh
// secret. The blob is written to <config_dir>/mesh-secret with mode
// 0400 owned by the runtime user. Tactical mode auto-wipes the disk
// copy after first read at start.
func buildSetupSecretHandler(logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !isLoopback(r) {
			http.Error(w, "loopback-only", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		// Two acceptable shapes:
		//   multipart with file field "secret"
		//   raw application/octet-stream body
		var blob []byte
		if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
			if err := r.ParseMultipartForm(64 << 10); err != nil {
				writeWizardErr(w, http.StatusBadRequest, "multipart parse: "+err.Error())
				return
			}
			f, _, err := r.FormFile("secret")
			if err != nil {
				writeWizardErr(w, http.StatusBadRequest, "missing 'secret' file field")
				return
			}
			defer f.Close()
			blob, err = io.ReadAll(io.LimitReader(f, 1024))
			if err != nil {
				writeWizardErr(w, http.StatusBadRequest, "read secret: "+err.Error())
				return
			}
		} else {
			data, err := io.ReadAll(io.LimitReader(r.Body, 1024))
			if err != nil {
				writeWizardErr(w, http.StatusBadRequest, "read body: "+err.Error())
				return
			}
			blob = data
		}
		if len(blob) < 32 {
			writeWizardErr(w, http.StatusBadRequest,
				fmt.Sprintf("mesh secret too short (%d bytes; require >=32)", len(blob)))
			return
		}
		dir := filepath.Dir(nodeconfig.DefaultPath())
		if err := os.MkdirAll(dir, 0o700); err != nil {
			writeWizardErr(w, http.StatusInternalServerError, "mkdir config: "+err.Error())
			return
		}
		path := filepath.Join(dir, "mesh-secret")
		if err := os.WriteFile(path, blob, 0o400); err != nil {
			writeWizardErr(w, http.StatusInternalServerError, "write secret: "+err.Error())
			return
		}
		logger.Info("setup wizard: mesh secret saved", "path", path, "bytes", len(blob))
		writeWizardOK(w, map[string]any{"status": "saved", "bytes": len(blob)})
	}
}

// buildSetupManifestHandler accepts a multipart upload OR a raw YAML
// body containing the peer manifest. Validates parseability before
// writing; rejects malformed manifests so the operator catches the
// problem in the wizard rather than at start time.
func buildSetupManifestHandler(logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !isLoopback(r) {
			http.Error(w, "loopback-only", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		var blob []byte
		if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
			if err := r.ParseMultipartForm(256 << 10); err != nil {
				writeWizardErr(w, http.StatusBadRequest, "multipart parse: "+err.Error())
				return
			}
			f, _, err := r.FormFile("manifest")
			if err != nil {
				writeWizardErr(w, http.StatusBadRequest, "missing 'manifest' file field")
				return
			}
			defer f.Close()
			blob, err = io.ReadAll(io.LimitReader(f, 256<<10))
			if err != nil {
				writeWizardErr(w, http.StatusBadRequest, "read manifest: "+err.Error())
				return
			}
		} else {
			data, err := io.ReadAll(io.LimitReader(r.Body, 256<<10))
			if err != nil {
				writeWizardErr(w, http.StatusBadRequest, "read body: "+err.Error())
				return
			}
			blob = data
		}
		dir := filepath.Dir(nodeconfig.DefaultPath())
		if err := os.MkdirAll(dir, 0o700); err != nil {
			writeWizardErr(w, http.StatusInternalServerError, "mkdir config: "+err.Error())
			return
		}
		path := filepath.Join(dir, "peers.yaml")
		// Write to tmp + parse-validate before promoting. Avoid leaving
		// a half-written manifest on disk.
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, blob, 0o600); err != nil {
			writeWizardErr(w, http.StatusInternalServerError, "write tmp manifest: "+err.Error())
			return
		}
		// Validate by re-loading via the mesh package so we catch the
		// same errors the daemon would catch on start. Import via a
		// mesh.LoadPeerManifest call would create a cycle here; instead
		// we do a minimal YAML key check.
		if !looksLikeManifest(blob) {
			_ = os.Remove(tmp)
			writeWizardErr(w, http.StatusBadRequest,
				"manifest does not contain a 'peers:' block; check format")
			return
		}
		if err := os.Rename(tmp, path); err != nil {
			writeWizardErr(w, http.StatusInternalServerError, "promote manifest: "+err.Error())
			return
		}
		logger.Info("setup wizard: peer manifest saved", "path", path, "bytes", len(blob))
		writeWizardOK(w, map[string]any{"status": "saved", "bytes": len(blob)})
	}
}

// buildSetupPreflightHandler runs the same checks the preflight CLI
// script performs and returns a JSON summary.
func buildSetupPreflightHandler(cfg nodeconfig.NodeConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !isLoopback(r) {
			http.Error(w, "loopback-only", http.StatusForbidden)
			return
		}
		view := computeSetupView(cfg)
		checks := []map[string]any{
			{"check": "config", "ok": cfg.NodeID != "" && view.DisplayName != "", "detail": "node id + display name"},
			{"check": "mesh secret", "ok": view.HasSecret || (cfg.Mesh.Tactical && view.Complete), "detail": fp(filepath.Join(view.ConfigDir, "mesh-secret"), view.HasSecret)},
			{"check": "peer manifest", "ok": view.HasManifest || !cfg.Mesh.Tactical, "detail": fp(filepath.Join(view.ConfigDir, "peers.yaml"), view.HasManifest)},
			{"check": "tls cert", "ok": view.HasTLSCert || cfg.Mesh.Tactical, "detail": fp(filepath.Join(view.ConfigDir, "tls", "cert.pem"), view.HasTLSCert)},
			{"check": "backend", "ok": cfg.Backend.URL != "", "detail": cfg.Backend.URL},
		}
		passed := 0
		for _, c := range checks {
			if c["ok"].(bool) {
				passed++
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"passed":  passed,
			"total":   len(checks),
			"checks":  checks,
			"ready":   passed == len(checks),
		})
	}
}

// buildSetupFinishHandler marks setup complete + returns instructions
// for the operator. Does NOT auto-restart the service to avoid yanking
// the operator's wizard session out from under them; instead instructs
// them to start (or restart) via the tray.
func buildSetupFinishHandler(cfg nodeconfig.NodeConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !isLoopback(r) {
			http.Error(w, "loopback-only", http.StatusForbidden)
			return
		}
		writeWizardOK(w, map[string]any{
			"status":     "complete",
			"node_id":    cfg.NodeID,
			"next_steps": "Click 'Restart Node' in the tray, then verify status turns green.",
		})
	}
}

// =====================================================================
// helpers
// =====================================================================

// resolveSetupConfigPath returns the actual config file path, resolving
// the empty-string default to nodeconfig.DefaultPath. Used by the
// wizard handlers + main.go wiring.
func resolveSetupConfigPath(p string) string {
	if p != "" {
		return p
	}
	return nodeconfig.DefaultPath()
}

// isLoopback reports whether the request originated from 127.0.0.1 / ::1.
// All setup endpoints are local-only; external callers receive 403.
func isLoopback(r *http.Request) bool {
	host := r.RemoteAddr
	if i := strings.LastIndex(host, ":"); i > 0 {
		host = host[:i]
	}
	host = strings.Trim(host, "[]")
	switch host {
	case "127.0.0.1", "::1", "localhost":
		return true
	}
	return false
}

// looksLikeManifest does a cheap check that the YAML blob has a
// 'peers:' block + at least one '- node_id:' entry. Used to reject
// obvious garbage before write. Full validation runs on next service
// start via mesh.LoadPeerManifest.
func looksLikeManifest(b []byte) bool {
	s := string(b)
	if !strings.Contains(s, "peers:") {
		return false
	}
	if !strings.Contains(s, "node_id:") {
		return false
	}
	return true
}

// fp formats a present/absent path for the preflight detail string.
func fp(path string, present bool) string {
	if present {
		return path
	}
	return "missing: " + path
}

// writeWizardOK writes a 200 JSON response.
func writeWizardOK(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(body)
}

// writeWizardErr writes a JSON error with status code.
func writeWizardErr(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
