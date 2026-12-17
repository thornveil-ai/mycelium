// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package main

import (
	"bytes"
	_ "embed"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"text/template"

	"github.com/jeranaias/mycelium/internal/nodeconfig"
)

//go:embed welcome.html
var welcomeHTMLRaw []byte

// welcomeView is the data the welcome.html template renders. The
// inviter fields are populated from query params (?from=<node-id> /
// ?addr=<host:port> / ?label=<friendly-name>) so the same page works
// for any inviter.
type welcomeView struct {
	InviterName string // friendly label (or node ID if not given)
	InviterAddr string // host:port the new node should peer with
	NodeID      string // inviter's node_id, optional
	OS          string // detected OS family from UA: "windows" | "darwin" | "linux" | ""
	Downloads   []welcomeDownload
}

// welcomeDownload describes one available installer/binary the node is
// serving from its --downloads-dir.
type welcomeDownload struct {
	OS         string // "windows" | "darwin" | "linux"
	DisplayOS  string // "Windows" | "macOS" | "Linux"
	Filename   string
	URL        string // /downloads/<filename>?invite=<addr>
	SizeMB     float64
	Recommended bool // true for the OS detected from User-Agent
}

// buildWelcomeHandler returns the GET /welcome handler. The handler
// looks at ?from=, ?addr=, ?label= query params for inviter context,
// detects the visiting browser's OS from User-Agent, and renders the
// welcome.html template with download buttons.
func buildWelcomeHandler(cfg nodeconfig.NodeConfig, downloadsDir string) http.HandlerFunc {
	tmpl, err := template.New("welcome").Parse(string(welcomeHTMLRaw))
	if err != nil {
		// Treat as a build-time bug: log and return a no-op handler.
		return func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "welcome template parse failed: "+err.Error(), http.StatusInternalServerError)
		}
	}

	return func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		view := welcomeView{
			InviterName: firstNonEmpty(q.Get("label"), q.Get("from"), cfg.DisplayName, cfg.NodeID),
			InviterAddr: firstNonEmpty(q.Get("addr"), bestInviterAddr(cfg)),
			NodeID:      firstNonEmpty(q.Get("from"), cfg.NodeID),
			OS:          detectVisitingOS(r.Header.Get("User-Agent")),
		}
		view.Downloads = listDownloads(downloadsDir, view.OS, view.InviterAddr)

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		var buf bytes.Buffer
		if err := tmpl.Execute(&buf, view); err != nil {
			http.Error(w, "template render failed: "+err.Error(), http.StatusInternalServerError)
			return
		}
		_, _ = w.Write(buf.Bytes())
	}
}

// detectVisitingOS classifies a User-Agent string into one of the three
// supported OS families. Returns "" if undetermined (handler still
// renders, just without a recommended download).
func detectVisitingOS(ua string) string {
	lower := strings.ToLower(ua)
	switch {
	case strings.Contains(lower, "windows"):
		return "windows"
	case strings.Contains(lower, "macintosh"), strings.Contains(lower, "mac os"):
		return "darwin"
	case strings.Contains(lower, "linux"), strings.Contains(lower, "x11"):
		return "linux"
	default:
		return ""
	}
}

// allowedDownloads enumerates the filenames the /downloads endpoint
// will serve. Any other filename returns 404. The "Primary" flag marks
// the user-facing installer per platform (vs. the raw daemon binary).
// Only one download per OS receives the "recommended for your OS" pill.
var allowedDownloads = map[string]struct {
	OS        string
	DisplayOS string
	Primary   bool // user-friendly installer, gets the recommended pill
}{
	"Mycelium-Setup.exe":              {"windows", "Windows", true},
	"mycelium-node-windows-amd64.exe": {"windows", "Windows (bare daemon)", false},
	"mycelium-node-linux-amd64":       {"linux", "Linux (x86_64)", true},
	"mycelium-node-linux-arm64":       {"linux", "Linux (arm64)", false},
	"mycelium-node-darwin-arm64":      {"darwin", "macOS (Apple Silicon)", true},
	"mycelium-node-darwin-amd64":      {"darwin", "macOS (Intel)", false},
}

// listDownloads scans dir for files matching allowedDownloads and
// returns one welcomeDownload per match. The slice is sorted so the
// recommended OS appears first.
func listDownloads(dir, recommendedOS, inviteAddr string) []welcomeDownload {
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []welcomeDownload
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		meta, ok := allowedDownloads[e.Name()]
		if !ok {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		urlPath := "/downloads/" + e.Name()
		if inviteAddr != "" {
			urlPath += "?invite=" + inviteAddr
		}
		out = append(out, welcomeDownload{
			OS:          meta.OS,
			DisplayOS:   meta.DisplayOS,
			Filename:    e.Name(),
			URL:         urlPath,
			SizeMB:      float64(fi.Size()) / (1 << 20),
			Recommended: meta.OS == recommendedOS && meta.Primary,
		})
	}
	// Recommended OS first; secondary order: matching-OS first, then alpha.
	sortDownloads(out, recommendedOS)
	return out
}

func sortDownloads(d []welcomeDownload, recommended string) {
	// Simple stable bubble sort: len(d) is at most ~5.
	for i := 0; i < len(d); i++ {
		for j := i + 1; j < len(d); j++ {
			if downloadLess(d[j], d[i], recommended) {
				d[i], d[j] = d[j], d[i]
			}
		}
	}
}

func downloadLess(a, b welcomeDownload, recommended string) bool {
	if a.Recommended != b.Recommended {
		return a.Recommended
	}
	if a.OS != b.OS && (a.OS == recommended || b.OS == recommended) {
		return a.OS == recommended
	}
	return a.Filename < b.Filename
}

// buildDownloadsHandler returns GET /downloads/{filename}. It enforces
// the allowedDownloads allowlist and serves files from --downloads-dir
// with correct Content-Type / Content-Disposition.
//
// When ?invite=<host:port> is present, the served filename is rewritten
// to embed the invite address. The Mycelium-Setup binary parses its own
// argv[0] for this pattern and auto-peers after install. Encoding:
// `:` -> `__` (double underscore); reversible without ambiguity since
// neither IPv4 hosts nor port numbers contain `_`.
func buildDownloadsHandler(downloadsDir string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		filename := strings.TrimPrefix(r.URL.Path, "/downloads/")
		if filename == "" || strings.ContainsAny(filename, `/\`) {
			http.NotFound(w, r)
			return
		}
		if _, ok := allowedDownloads[filename]; !ok {
			http.NotFound(w, r)
			return
		}
		full := filepath.Join(downloadsDir, filename)
		f, err := os.Open(full)
		if err != nil {
			if os.IsNotExist(err) {
				http.Error(w, fmt.Sprintf("%s not staged on this node; the inviter has not built/copied a release binary", filename), http.StatusNotFound)
				return
			}
			http.Error(w, "open: "+err.Error(), http.StatusInternalServerError)
			return
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			http.Error(w, "stat: "+err.Error(), http.StatusInternalServerError)
			return
		}
		serveName := filename
		if invite := r.URL.Query().Get("invite"); invite != "" {
			serveName = embedInviteInFilename(filename, invite)
		}
		w.Header().Set("Content-Type", contentTypeFor(filename))
		w.Header().Set("Content-Length", fmt.Sprintf("%d", st.Size()))
		w.Header().Set("Content-Disposition", `attachment; filename="`+serveName+`"`)
		w.Header().Set("Cache-Control", "no-store")
		http.ServeContent(w, r, serveName, st.ModTime(), f)
	}
}

// embedInviteInFilename rewrites a base filename to carry an invite
// address. "Mycelium-Setup.exe" + "100.90.15.26:8092" becomes
// "Mycelium-Setup--inv-100.90.15.26__8092.exe". The setup binary
// reverses this by reading os.Args[0].
func embedInviteInFilename(name, invite string) string {
	encoded := strings.ReplaceAll(invite, ":", "__")
	dot := strings.LastIndex(name, ".")
	if dot == -1 {
		return name + "--inv-" + encoded
	}
	return name[:dot] + "--inv-" + encoded + name[dot:]
}

// DecodeInviteFromFilename is the inverse of embedInviteInFilename.
// Exported so cmd/mycelium-setup can reuse the logic without
// re-implementing it. Returns "" if the filename has no embedded invite.
//
// Only known executable extensions (.exe) are stripped; the address
// itself may contain dots (IPv4) which we must not chop off. Files with
// no extension (Linux/macOS binaries) are decoded as-is.
func DecodeInviteFromFilename(name string) string {
	const sep = "--inv-"
	idx := strings.Index(name, sep)
	if idx == -1 {
		return ""
	}
	tail := name[idx+len(sep):]
	for _, ext := range []string{".exe"} {
		if strings.HasSuffix(tail, ext) {
			tail = tail[:len(tail)-len(ext)]
			break
		}
	}
	if tail == "" {
		return ""
	}
	return strings.ReplaceAll(tail, "__", ":")
}

func contentTypeFor(name string) string {
	switch {
	case strings.HasSuffix(name, ".exe"):
		return "application/vnd.microsoft.portable-executable"
	default:
		return "application/octet-stream"
	}
}

// bestInviterAddr returns the most-likely-useful host:port for a friend
// to peer with. Prefers Tailscale, then LAN, then loopback. Falls back
// to "localhost:<port>" if no usable interface is found.
func bestInviterAddr(cfg nodeconfig.NodeConfig) string {
	candidates := collectShareCandidates(cfg)
	if len(candidates) == 0 {
		return fmt.Sprintf("127.0.0.1:%d", cfg.Mesh.ListenPort)
	}
	for _, c := range candidates {
		if c.Label == "Tailscale" {
			return c.Address
		}
	}
	for _, c := range candidates {
		if c.Label == "LAN" {
			return c.Address
		}
	}
	return candidates[0].Address
}

// firstNonEmpty returns the first non-empty string from the args.
func firstNonEmpty(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}

// resolveDownloadsDir picks the directory the welcome+downloads
// handlers should serve from. Order: explicit flag, ./downloads
// next to the running binary, the binary's own directory.
func resolveDownloadsDir(explicit string) string {
	if explicit != "" {
		return explicit
	}
	exe, err := os.Executable()
	if err == nil {
		base := filepath.Dir(exe)
		dl := filepath.Join(base, "downloads")
		if st, err := os.Stat(dl); err == nil && st.IsDir() {
			return dl
		}
		return base
	}
	return ""
}

// (compile-time) ensure io.Reader stays imported if we extend the
// handler later to stream from non-file sources.
var _ io.Reader = bytes.NewReader(nil)
var _ fs.File = (*os.File)(nil)
