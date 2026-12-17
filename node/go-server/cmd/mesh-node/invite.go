// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Invite minting: CLI subcommand `mycelium-node invite` and dashboard
// API endpoint `POST /dashboard/api/invite`. Both produce a single
// signed invite token plus the operator-friendly transport encodings:
//
//   - Raw token (HMAC-signed, single-use, time-bound)
//   - mycelium:// URL the new device opens to auto-join
//   - 5-word phrase (radio-friendly hand-transcription fallback)
//   - QR code (PNG bytes for the dashboard; ASCII for the CLI)
//
// The dashboard endpoint is the load-bearing UX: admin clicks "Issue
// Invite" in the Add Teammate panel, the page renders the QR + URL +
// 5 words. New operator scans the QR with their phone's built-in
// camera, OR the team admin reads the 5 words on the radio.

package main

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/skip2/go-qrcode"

	"github.com/jeranaias/mycelium/internal/mesh"
	"github.com/jeranaias/mycelium/internal/nodeconfig"
)

// =====================================================================
// CLI: mycelium-node invite
// =====================================================================

func runInvite(args []string) error {
	fs := flag.NewFlagSet("invite", flag.ContinueOnError)
	configPath := fs.String("config", "", "Path to node-config.yaml")
	ttl := fs.Duration("ttl", 1*time.Hour, "Invite lifetime (e.g. 30m, 4h, 24h)")
	audience := fs.String("audience", "", "Audience binding (default: mesh ID or node ID)")
	jsonOut := fs.Bool("json", false, "Emit JSON instead of human text")
	asciiQR := fs.Bool("qr", true, "Print an ASCII QR alongside the token")
	if err := fs.Parse(args); err != nil {
		return err
	}

	cfg, err := loadOrSuggestInit(*configPath)
	if err != nil {
		return err
	}
	signer, err := loadOrCreateSigner(cfg)
	if err != nil {
		return err
	}

	tok, err := signer.Mint(cfg.NodeID, *ttl, *audience)
	if err != nil {
		return fmt.Errorf("mint invite: %w", err)
	}

	out := buildInviteOutput(tok, cfg, *ttl)
	if *jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(out)
	}

	fmt.Printf("Invite for mesh %q (issuer: %s)\n", out.Audience, out.Issuer)
	fmt.Printf("  expires: %s (%s from now)\n", out.ExpiresAt, *ttl)
	fmt.Println()
	fmt.Printf("URL (operator clicks this on the new device):\n  %s\n\n", out.URL)
	fmt.Printf("5-word phrase (radio-friendly fallback):\n  %s\n\n", strings.Join(out.Words, " "))
	fmt.Printf("Raw token (advanced):\n  %s\n\n", out.Token)

	if *asciiQR {
		qr, err := qrcode.New(out.URL, qrcode.Medium)
		if err == nil {
			fmt.Println("QR (scan with phone camera):")
			fmt.Println(qr.ToSmallString(false))
		}
	}
	return nil
}

// =====================================================================
// Dashboard API: POST /dashboard/api/invite
// =====================================================================

type issueInviteRequest struct {
	TTLSeconds int    `json:"ttl_seconds,omitempty"` // default 3600
	Audience   string `json:"audience,omitempty"`     // default mesh ID
}

type issueInviteResponse struct {
	Token     string    `json:"token"`
	URL       string    `json:"url"`
	Words     []string  `json:"words"`
	QRPNGB64  string    `json:"qr_png_b64"`        // data: image/png;base64,...
	Issuer    string    `json:"issuer"`
	Audience  string    `json:"audience"`
	ExpiresAt time.Time `json:"expires_at"`
	TTL       string    `json:"ttl"`
}

// buildIssueInviteHandler returns POST /dashboard/api/invite. Loopback
// only. Mints an invite via the live mesh's signer (preserving JTI
// tracking + audience binding); when the running mesh has no signer
// configured (legacy / dev), falls back to the same on-disk secret
// the daemon would use at next start.
func buildIssueInviteHandler(cfg nodeconfig.NodeConfig, m *mesh.Mesh) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !isLoopback(r) {
			http.Error(w, "loopback-only", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		var req issueInviteRequest
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&req) // empty body OK
		}
		ttl := time.Duration(req.TTLSeconds) * time.Second
		if ttl <= 0 {
			ttl = time.Hour
		}

		var signer *mesh.InviteSigner
		if m != nil {
			signer = m.Invites()
		}
		if signer == nil {
			// Legacy mode: load on-disk secret + create an ephemeral
			// signer just for this issuance. Same JTI cache is NOT
			// shared with the running daemon; that is OK because in
			// legacy mode the daemon does not enforce JTI either.
			fb, err := loadOrCreateSigner(cfg)
			if err != nil {
				writeJSONErr(w, http.StatusInternalServerError, "no signer + cannot create one: "+err.Error())
				return
			}
			signer = fb
		}

		tok, err := signer.Mint(cfg.NodeID, ttl, req.Audience)
		if err != nil {
			writeJSONErr(w, http.StatusInternalServerError, "mint: "+err.Error())
			return
		}
		resp := buildInviteOutput(tok, cfg, ttl)
		// Attach QR PNG (data URI ready to drop into <img src=...>).
		if pngBytes, err := qrcode.Encode(resp.URL, qrcode.Medium, 256); err == nil {
			resp.QRPNGB64 = "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes)
		}
		writeJSONOK(w, resp)
	}
}

// =====================================================================
// Add Teammate page (operator-facing)
// =====================================================================

const addDevicePageHTML = `<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8">
<title>Add Teammate</title>
<meta name="viewport" content="width=device-width, initial-scale=1">
<style>
  body { font: 15px/1.5 -apple-system, BlinkMacSystemFont, "Segoe UI", system-ui, sans-serif;
         background:#0a0e14; color:#d7dde3; margin:0; padding:24px;
         min-height:100vh; display:flex; align-items:center; justify-content:center; }
  .card { max-width:560px; width:100%; background:#11161d; border:1px solid #2a3340;
          border-radius:10px; padding:22px 26px; }
  h1 { margin:0 0 6px; font-size:20px; }
  .lead { color:#6e7986; margin:0 0 18px; font-size:14px; }
  .row { display:flex; gap:14px; align-items:flex-start; margin:14px 0; }
  .qr { background:#fff; padding:8px; border-radius:6px; flex-shrink:0; }
  .qr img { display:block; width:200px; height:200px; }
  .field { flex:1; }
  .field label { display:block; font-size:12px; color:#6e7986; margin-bottom:3px; }
  .field input, .field code { width:100%; padding:8px 10px; background:#0a0e14; color:#d7dde3;
            border:1px solid #2a3340; border-radius:5px; font-family: ui-monospace, Menlo, Consolas, monospace;
            font-size:13px; word-break:break-all; display:block; }
  .field code { display:block; padding:10px 12px; }
  .words { font-size:18px; letter-spacing:0.5px; color:#3fb950; }
  .meta { color:#6e7986; font-size:12px; margin-top:10px; }
  button { padding:10px 18px; border-radius:6px; border:0; background:#58a6ff;
           color:#000; cursor:pointer; font:inherit; font-weight:500; }
  button.copy { background:#11161d; color:#58a6ff; border:1px solid #2a3340;
                padding:6px 10px; font-size:12px; }
  .ttl-row { display:flex; gap:10px; align-items:center; margin-bottom:14px; }
  .ttl-row select { background:#0a0e14; color:#d7dde3; border:1px solid #2a3340;
                    border-radius:5px; padding:8px 10px; font:inherit; }
  .err { color:#f85149; margin:8px 0; min-height:16px; }
</style></head><body>
<div class="card">
  <h1>Add Teammate to Mycelium</h1>
  <p class="lead">Hand the invite to a teammate. They scan the QR with their phone camera, paste the URL, or type the 5-word phrase.</p>

  <div class="ttl-row">
    <label for="ttl">Invite valid for:</label>
    <select id="ttl">
      <option value="900">15 minutes</option>
      <option value="3600" selected>1 hour</option>
      <option value="14400">4 hours</option>
      <option value="86400">24 hours</option>
    </select>
    <button id="issue">Issue Invite</button>
  </div>
  <div class="err" id="err"></div>

  <div id="result" style="display:none">
    <div class="row">
      <div class="qr"><img id="qr" alt="QR code"></div>
      <div class="field">
        <label>5-word phrase (read on radio)</label>
        <code class="words" id="words"></code>
        <div style="margin-top:14px"></div>
        <label>URL (paste in browser on new device)</label>
        <code id="url_text"></code>
        <button class="copy" id="copy_url">Copy URL</button>
      </div>
    </div>
    <div class="meta" id="meta"></div>
  </div>
</div>
<script>
  const $ = id => document.getElementById(id);
  $('issue').onclick = async () => {
    $('err').textContent = '';
    const ttl = parseInt($('ttl').value, 10);
    const r = await fetch('/dashboard/api/invite', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ ttl_seconds: ttl }),
    });
    const j = await r.json().catch(() => null);
    if (!r.ok || !j) { $('err').textContent = (j && j.error) || ('HTTP ' + r.status); return; }
    $('qr').src = j.qr_png_b64;
    $('words').textContent = j.words.join('  ');
    $('url_text').textContent = j.url;
    $('meta').textContent = 'Audience: ' + j.audience + '   Expires: ' + j.expires_at;
    $('result').style.display = 'block';
  };
  $('copy_url').onclick = async () => {
    const url = $('url_text').textContent;
    try { await navigator.clipboard.writeText(url); $('copy_url').textContent = 'Copied!'; }
    catch (e) { $('copy_url').textContent = 'Copy failed'; }
    setTimeout(() => { $('copy_url').textContent = 'Copy URL'; }, 1500);
  };
</script>
</body></html>`

func buildAddDeviceHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !isLoopback(r) {
			http.Error(w, "loopback-only", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(addDevicePageHTML))
	}
}

// =====================================================================
// Helpers
// =====================================================================

// inviteOutput is the shared shape for the CLI + API invite responses.
type inviteOutput struct {
	Token     string    `json:"token"`
	URL       string    `json:"url"`
	Words     []string  `json:"words"`
	QRPNGB64  string    `json:"qr_png_b64,omitempty"`
	Issuer    string    `json:"issuer"`
	Audience  string    `json:"audience"`
	ExpiresAt time.Time `json:"expires_at"`
	TTL       string    `json:"ttl"`
}

func buildInviteOutput(token string, cfg nodeconfig.NodeConfig, ttl time.Duration) issueInviteResponse {
	audience := cfg.Mesh.MeshID
	if audience == "" {
		audience = cfg.NodeID
	}
	listenPort := cfg.Mesh.ListenPort
	if listenPort == 0 {
		listenPort = 8092
	}
	q := url.Values{}
	q.Set("token", token)
	mu := url.URL{
		Scheme:   "mycelium",
		Host:     fmt.Sprintf("%s:%d", cfg.NodeID, listenPort),
		Path:     "/join",
		RawQuery: q.Encode(),
	}
	return issueInviteResponse{
		Token:     token,
		URL:       mu.String(),
		Words:     mesh.MnemonicFingerprint(token),
		Issuer:    cfg.NodeID,
		Audience:  audience,
		ExpiresAt: time.Now().Add(ttl).UTC(),
		TTL:       ttl.String(),
	}
}

// loadOrCreateSigner returns a working InviteSigner backed by the
// on-disk mesh secret. If the secret file is missing, generates one
// and saves it (admin convenience). Used by both the CLI and the API
// fallback path.
func loadOrCreateSigner(cfg nodeconfig.NodeConfig) (*mesh.InviteSigner, error) {
	secretPath := cfg.Mesh.MeshSecretPath
	if secretPath == "" {
		secretPath = fmt.Sprintf("%s/mesh-secret", configDir(cfg))
	}
	var secret []byte
	if data, err := os.ReadFile(secretPath); err == nil {
		secret = data
	} else {
		// Generate + persist a fresh 32-byte secret. This is a
		// convenience for admin first-run; production deploys are
		// expected to provision the secret via the wizard or the
		// signed install bundle.
		secret = make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			return nil, fmt.Errorf("rand: %w", err)
		}
		if err := os.WriteFile(secretPath, secret, 0o400); err != nil {
			return nil, fmt.Errorf("save mesh secret: %w", err)
		}
	}
	audience := cfg.Mesh.MeshID
	if audience == "" {
		audience = cfg.NodeID
	}
	return mesh.NewInviteSigner(mesh.InviteSignerOptions{
		Secret: secret,
		MeshID: audience,
	})
}

// configDir returns the directory containing node-config.yaml, used
// by loadOrCreateSigner to find the mesh-secret sibling file.
func configDir(_ nodeconfig.NodeConfig) string {
	return filepath_dir(nodeconfig.DefaultPath())
}

// filepath_dir is filepath.Dir without the import noise (tests live
// in the same package and we already pull in stdlib elsewhere).
func filepath_dir(p string) string {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '/' || p[i] == '\\' {
			return p[:i]
		}
	}
	return "."
}

// writeJSONErr writes a JSON {"error": "..."} response with status.
func writeJSONErr(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// stripBOM removes the optional UTF-8 BOM from a byte slice. Operators
// who paste a token from Notepad on Windows sometimes include the BOM;
// trimming it here saves a head-scratch.
func stripBOM(b []byte) []byte {
	bom := []byte{0xef, 0xbb, 0xbf}
	if bytes.HasPrefix(b, bom) {
		return b[len(bom):]
	}
	return b
}
