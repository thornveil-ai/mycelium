// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Command mycelium-tray is the system-tray companion for mycelium-node.
// It puts an icon in the OS notification area, polls the local node's
// /health endpoint, and gives the user a one-click way to:
//
//   - Open the dashboard in a browser
//   - Copy the best share link
//   - Quit the node + tray together
//
// On startup, mycelium-tray probes http://127.0.0.1:<port>/health. If
// the node responds, it attaches. If nothing answers, it spawns
// `mycelium-node start` as a child process and supervises it (kills on
// exit).
//
// The tray binary is intentionally separate from mycelium-node so that
// headless deployments (servers, no-GUI Linux boxes) can run the daemon
// alone, while desktop users get the GUI by installing both binaries.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"fyne.io/systray"

	"github.com/jeranaias/mycelium/internal/nodeconfig"
)

// version is set via -ldflags at release time.
var version = "dev"

// supervisor holds runtime state shared between menu callbacks and the
// background poller.
type supervisor struct {
	configPath string
	nodeBin    string
	cfg        atomic.Pointer[nodeconfig.NodeConfig]
	child      atomic.Pointer[exec.Cmd]
	lastStatus atomic.Value // string

	mTitle    *systray.MenuItem
	mStatus   *systray.MenuItem
	mPeerCt   *systray.MenuItem
	mMeshMap  *systray.MenuItem
	mDash     *systray.MenuItem
	mAddPeer  *systray.MenuItem
	mCopyLink *systray.MenuItem
	mRestart  *systray.MenuItem
	mPanic    *systray.MenuItem
	mQuit     *systray.MenuItem

	// AI mesh menu items (the distributed-MoE coordinator + workers).
	// These appear when mycelium-ai is on PATH; otherwise they are
	// disabled with an explanatory tooltip. Status auto-refreshes
	// every 5 sec via /healthz on the coordinator port.
	mAIHeader *systray.MenuItem
	mAIStatus *systray.MenuItem
	mAIChat   *systray.MenuItem
	mAIStart  *systray.MenuItem
	mAIStop   *systray.MenuItem

	bestShareURI atomic.Value // string

	// aiPort is the coordinator's local HTTP port. Default 8094 matches
	// scripts/mycelium-mesh-setup.sh + mesh.yaml's coordinator.port.
	aiPort int

	// panicArmed tracks whether the operator has initiated the
	// double-tap-to-confirm zeroize gesture. Set to a positive Unix
	// nanosecond on first click; cleared after the confirm window
	// elapses or the second click fires the wipe. Storing the deadline
	// rather than a bool avoids a separate Timer goroutine + race.
	panicArmedUntilNs atomic.Int64
}

// panicConfirmWindow is how long the operator has to double-tap PANIC
// to confirm. 3 seconds: long enough that a single fat-finger does not
// fire the wipe, short enough that an operator under stress does not
// time out before the second tap.
const panicConfirmWindow = 3 * time.Second

func main() {
	var (
		configPath = flag.String("config", "", "Path to node-config.yaml")
		nodeBin    = flag.String("node-bin", "", "Path to mycelium-node binary (default: alongside this binary)")
		showVer    = flag.Bool("version", false, "Print version and exit")
	)
	flag.Parse()

	if *showVer {
		fmt.Printf("mycelium-tray %s (%s/%s, %s)\n",
			version, runtime.GOOS, runtime.GOARCH, runtime.Version())
		return
	}

	sup := &supervisor{
		configPath: *configPath,
		nodeBin:    resolveNodeBinary(*nodeBin),
		aiPort:     8094,
	}
	sup.lastStatus.Store("starting")
	sup.bestShareURI.Store("")

	cfg, err := loadOrInitConfig(sup.configPath, sup.nodeBin)
	if err != nil {
		log.Printf("tray: config load failed: %v", err)
		// Continue anyway; we'll show "error" state in the tray.
	} else {
		sup.cfg.Store(&cfg)
	}

	// Start mycelium-node as a child if not already running.
	if !healthOK(cfg) {
		if err := sup.spawnNode(); err != nil {
			log.Printf("tray: failed to spawn mycelium-node: %v", err)
		}
	}

	systray.Run(sup.onReady, sup.onExit)
}

// onReady builds the tray menu. Called by systray.Run after the OS has
// allocated the tray slot.
func (s *supervisor) onReady() {
	systray.SetIcon(iconForStatus("starting"))
	systray.SetTitle("Mycelium")
	systray.SetTooltip("Mycelium mesh node")

	s.mTitle = systray.AddMenuItem("Mycelium Node", "Mycelium status overview")
	s.mTitle.Disable()
	s.mStatus = systray.AddMenuItem("Status: starting ...", "Current mesh status")
	s.mStatus.Disable()
	s.mPeerCt = systray.AddMenuItem("Peers: 0", "Online peers / total peers")
	s.mPeerCt.Disable()

	systray.AddSeparator()

	s.mMeshMap = systray.AddMenuItem("Open Mesh Map", "Open the visual team mesh map (popup-style)")
	s.mDash = systray.AddMenuItem("Open Dashboard", "Open the full web dashboard in your browser")
	s.mAddPeer = systray.AddMenuItem("Add Teammate ...", "Open the Add Device panel to invite a teammate's node")
	s.mCopyLink = systray.AddMenuItem("Copy Share Link", "Copy this node's best share link to the clipboard")
	s.mRestart = systray.AddMenuItem("Restart Node", "Stop and restart the mycelium-node process")

	systray.AddSeparator()

	// Tactical AI mesh submenu. Status updates from coordinator /healthz.
	s.mAIHeader = systray.AddMenuItem("Tactical AI", "Distributed Gemma-4-26B across the mesh")
	s.mAIHeader.Disable()
	s.mAIStatus = systray.AddMenuItem("AI: checking ...", "Coordinator + worker health")
	s.mAIStatus.Disable()
	s.mAIChat = systray.AddMenuItem("Open AI Chat", "Open the operator chat UI in your browser")
	s.mAIStart = systray.AddMenuItem("Start AI Mesh", "Spawn workers + coordinator (mycelium-ai start)")
	s.mAIStop = systray.AddMenuItem("Stop AI Mesh", "Stop workers + coordinator (mycelium-ai stop)")

	systray.AddSeparator()

	s.mPanic = systray.AddMenuItem("PANIC: ZEROIZE", "Wipe Mycelium identity + secrets from disk. Click twice within 3 seconds to confirm.")

	systray.AddSeparator()

	s.mQuit = systray.AddMenuItem("Quit", "Stop the mesh node and exit")

	go s.menuLoop()
	go s.pollLoop(context.Background())
}

// onExit is called when the user clicks Quit. We kill the child node
// process so the user gets a clean teardown.
func (s *supervisor) onExit() {
	if c := s.child.Load(); c != nil && c.Process != nil {
		_ = c.Process.Kill()
	}
}

// menuLoop dispatches clicks on the menu items. Each item exposes a
// ClickedCh that fires once per click.
func (s *supervisor) menuLoop() {
	for {
		select {
		case <-s.mMeshMap.ClickedCh:
			s.openMeshMap()
		case <-s.mDash.ClickedCh:
			s.openDashboard()
		case <-s.mAddPeer.ClickedCh:
			s.openAddTeammate()
		case <-s.mCopyLink.ClickedCh:
			s.copyShareLink()
		case <-s.mRestart.ClickedCh:
			s.restartNode()
		case <-s.mAIChat.ClickedCh:
			s.openAIChat()
		case <-s.mAIStart.ClickedCh:
			s.startAIMesh()
		case <-s.mAIStop.ClickedCh:
			s.stopAIMesh()
		case <-s.mPanic.ClickedCh:
			s.handlePanicClick()
		case <-s.mQuit.ClickedCh:
			systray.Quit()
			return
		}
	}
}

// openAIChat opens the operator chat UI served by the coordinator.
func (s *supervisor) openAIChat() {
	url := fmt.Sprintf("http://localhost:%d/", s.aiPort)
	if err := openBrowser(url); err != nil {
		log.Printf("tray: openAIChat: %v", err)
	}
}

// startAIMesh runs `mycelium-ai start` in the background. Output goes
// to the same log files mycelium-ai already uses (/tmp/mycelium-ai-logs).
func (s *supervisor) startAIMesh() {
	bin := resolveAIBinary()
	if bin == "" {
		log.Printf("tray: startAIMesh: mycelium-ai not on PATH")
		return
	}
	cmd := exec.Command(bin, "start")
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		log.Printf("tray: startAIMesh: %v", err)
		return
	}
	// Don't wait; mycelium-ai start blocks until ready (~3-5 minutes).
	// Operator sees the menu items update via the AI poll loop.
	go func() { _ = cmd.Wait() }()
}

// stopAIMesh runs `mycelium-ai stop`. Returns immediately; SIGTERMs
// take 10-30 seconds for graceful shutdown.
func (s *supervisor) stopAIMesh() {
	bin := resolveAIBinary()
	if bin == "" {
		log.Printf("tray: stopAIMesh: mycelium-ai not on PATH")
		return
	}
	cmd := exec.Command(bin, "stop")
	if err := cmd.Run(); err != nil {
		log.Printf("tray: stopAIMesh: %v", err)
	}
}

// resolveAIBinary returns a path to mycelium-ai, or "" if not found.
// Looks in PATH and in the install prefix alongside the tray binary.
func resolveAIBinary() string {
	if p, err := exec.LookPath("mycelium-ai"); err == nil {
		return p
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		for _, cand := range []string{
			filepath.Join(dir, "mycelium-ai"),
			filepath.Join(dir, "mycelium-ai.exe"),
		} {
			if _, err := os.Stat(cand); err == nil {
				return cand
			}
		}
	}
	// Last resort: check the standard /opt/mycelium layout used by
	// the systemd-managed install on Linux.
	for _, cand := range []string{
		"/opt/mycelium/node/python/bin/mycelium-ai",
		"/usr/local/bin/mycelium-ai",
	} {
		if _, err := os.Stat(cand); err == nil {
			return cand
		}
	}
	return ""
}

// pollLoop refreshes the tray title + icon every 5 seconds based on
// /dashboard/api/state from the local node.
func (s *supervisor) pollLoop(ctx context.Context) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	s.refresh()
	s.refreshAI()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			s.refresh()
			s.refreshAI()
		}
	}
}

// refreshAI pulls /healthz from the local coordinator and updates the
// AI menu items. Silently degrades to "AI: not running" if the
// coordinator is offline -- operators can click Start AI Mesh to bring
// it up.
func (s *supervisor) refreshAI() {
	url := fmt.Sprintf("http://localhost:%d/healthz", s.aiPort)
	client := &http.Client{Timeout: 1500 * time.Millisecond}
	resp, err := client.Get(url)
	if err != nil {
		s.mAIStatus.SetTitle("AI: not running")
		s.mAIStop.Disable()
		s.mAIChat.Disable()
		s.mAIStart.Enable()
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		s.mAIStatus.SetTitle("AI: loading ...")
		s.mAIStop.Enable()
		s.mAIChat.Disable()
		s.mAIStart.Disable()
		return
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var h struct {
		Status              string `json:"status"`
		Mode                string `json:"mode"`
		MeshWorkers         int    `json:"mesh_workers"`
		MeshWorkersHealthy  int    `json:"mesh_workers_healthy"`
		MeshExpertSlots     int    `json:"mesh_expert_slots"`
		FallbackLoaded      bool   `json:"fallback_loaded"`
	}
	if err := json.Unmarshal(body, &h); err != nil {
		s.mAIStatus.SetTitle("AI: ?")
		return
	}
	var label string
	switch h.Mode {
	case "mesh":
		label = fmt.Sprintf("AI: ready (%d teammates)", h.MeshWorkers)
	case "degraded":
		label = fmt.Sprintf("AI: degraded (%d/%d teammates)",
			h.MeshWorkersHealthy, h.MeshWorkers)
	case "local":
		if h.FallbackLoaded {
			label = "AI: solo (local fallback)"
		} else {
			label = "AI: solo (dense-only)"
		}
	default:
		label = "AI: " + h.Mode
	}
	s.mAIStatus.SetTitle(label)
	s.mAIStart.Disable()
	s.mAIStop.Enable()
	s.mAIChat.Enable()
}

// refresh pulls /dashboard/api/state and updates the tray UI.
func (s *supervisor) refresh() {
	cfg := s.cfg.Load()
	if cfg == nil {
		return
	}
	url := fmt.Sprintf("http://127.0.0.1:%d/dashboard/api/state", cfg.Mesh.ListenPort)

	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		s.applyState("error", 0, 0, "")
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		s.applyState("error", 0, 0, "")
		return
	}

	var state struct {
		Mesh struct {
			Status          string `json:"status"`
			PeerCount       int    `json:"peer_count"`
			OnlinePeerCount int    `json:"online_peer_count"`
		} `json:"mesh"`
		Share []struct {
			Label string `json:"label"`
			URI   string `json:"uri"`
		} `json:"share"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&state); err != nil {
		s.applyState("error", 0, 0, "")
		return
	}

	best := ""
	for _, c := range state.Share {
		if c.Label == "Loopback" {
			continue
		}
		best = c.URI
		break
	}
	if best == "" && len(state.Share) > 0 {
		best = state.Share[0].URI
	}
	s.bestShareURI.Store(best)

	s.applyState(state.Mesh.Status, state.Mesh.OnlinePeerCount, state.Mesh.PeerCount, best)
}

// applyState writes the latest status into the tray UI.
func (s *supervisor) applyState(status string, online, total int, _ string) {
	s.lastStatus.Store(status)
	systray.SetIcon(iconForStatus(status))

	cfg := s.cfg.Load()
	displayName := "Mycelium"
	if cfg != nil && cfg.DisplayName != "" {
		displayName = cfg.DisplayName
	}
	systray.SetTooltip(fmt.Sprintf("Mycelium: %s (%d/%d peers)", status, online, total))

	s.mTitle.SetTitle(displayName)
	switch status {
	case "healthy":
		s.mStatus.SetTitle("Status: HEALTHY")
	case "degraded":
		s.mStatus.SetTitle("Status: DEGRADED")
	case "isolated":
		s.mStatus.SetTitle("Status: ISOLATED")
	case "error":
		s.mStatus.SetTitle("Status: NODE UNREACHABLE")
	default:
		s.mStatus.SetTitle("Status: " + status)
	}
	s.mPeerCt.SetTitle(fmt.Sprintf("Peers: %d online / %d total", online, total))
}

// openDashboard opens the dashboard URL in the user's default browser.
func (s *supervisor) openDashboard() {
	cfg := s.cfg.Load()
	if cfg == nil {
		return
	}
	url := fmt.Sprintf("http://127.0.0.1:%d/dashboard", cfg.Mesh.ListenPort)
	if err := openBrowser(url); err != nil {
		log.Printf("tray: failed to open browser: %v", err)
	}
}

// openMeshMap launches the focused mesh map page in browser app-mode
// when possible (Chrome/Edge --app=URL gives a borderless popup that
// feels native). Falls back to a normal browser tab.
func (s *supervisor) openMeshMap() {
	cfg := s.cfg.Load()
	if cfg == nil {
		return
	}
	url := fmt.Sprintf("http://127.0.0.1:%d/mesh-map", cfg.Mesh.ListenPort)
	if err := openBrowserApp(url); err != nil {
		log.Printf("tray: failed to open mesh map: %v", err)
	}
}

// openAddTeammate opens the dashboard's Add Device panel directly.
// Operator clicks Add Teammate -> browser pops to the QR + token entry
// page, no need to hunt through menus.
func (s *supervisor) openAddTeammate() {
	cfg := s.cfg.Load()
	if cfg == nil {
		return
	}
	url := fmt.Sprintf("http://127.0.0.1:%d/dashboard/add-device", cfg.Mesh.ListenPort)
	if err := openBrowser(url); err != nil {
		log.Printf("tray: failed to open Add Device panel: %v", err)
	}
}

// handlePanicClick implements the double-tap-to-confirm zeroize gesture.
// First click arms the panic for panicConfirmWindow seconds and updates
// the menu label. A second click within that window fires the wipe.
// Outside the window the panic disarms automatically; click counter
// resets to "first click" again.
func (s *supervisor) handlePanicClick() {
	now := time.Now().UnixNano()
	deadline := s.panicArmedUntilNs.Load()
	if now < deadline {
		// Confirmed: fire the zeroize.
		s.panicArmedUntilNs.Store(0)
		s.firePanicZeroize()
		return
	}
	// First click: arm.
	s.panicArmedUntilNs.Store(now + panicConfirmWindow.Nanoseconds())
	s.mPanic.SetTitle("PANIC: CLICK AGAIN TO CONFIRM (3s)")
	go func() {
		time.Sleep(panicConfirmWindow + 200*time.Millisecond)
		// If the deadline still matches our arm time (operator did
		// not click again), disarm + restore label.
		if s.panicArmedUntilNs.Load() == now+panicConfirmWindow.Nanoseconds() {
			s.panicArmedUntilNs.Store(0)
			s.mPanic.SetTitle("PANIC: ZEROIZE")
		}
	}()
}

// firePanicZeroize stops the supervised mycelium-node process + invokes
// `mycelium-node zeroize`. Plays an audio cue + updates the tray
// label so the operator gets immediate feedback. After this returns,
// the device has nothing useful left for adversary disk forensics.
func (s *supervisor) firePanicZeroize() {
	playPanicSound()
	s.mPanic.SetTitle("PANIC: WIPING ...")

	// Stop the supervised child first so file locks release.
	if c := s.child.Load(); c != nil && c.Process != nil {
		_ = c.Process.Kill()
		_ = c.Wait()
	}

	args := []string{"zeroize"}
	if s.configPath != "" {
		args = append(args, "--config", s.configPath)
	}
	cmd := exec.Command(s.nodeBin, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		log.Printf("tray: zeroize FAILED: %v output=%s", err, out)
		s.mPanic.SetTitle("PANIC: ZEROIZE FAILED -- check journal")
		return
	}
	log.Printf("tray: zeroize OK: %s", strings.TrimSpace(string(out)))
	s.mPanic.SetTitle("PANIC: ZEROIZED -- exit + redeploy required")
	s.mStatus.SetTitle("Status: ZEROIZED")
	systray.SetIcon(iconForStatus("error"))
	systray.SetTooltip("Mycelium: zeroized. Re-init required.")
}

// copyShareLink writes the best share URI to the clipboard. Uses the
// platform native command since we don't want a CGO clipboard dep.
func (s *supervisor) copyShareLink() {
	uri, _ := s.bestShareURI.Load().(string)
	if uri == "" {
		return
	}
	if err := setClipboard(uri); err != nil {
		log.Printf("tray: clipboard copy failed: %v", err)
	}
}

// restartNode kills the supervised child (if any) and respawns it.
func (s *supervisor) restartNode() {
	if c := s.child.Load(); c != nil && c.Process != nil {
		_ = c.Process.Kill()
		_ = c.Wait()
	}
	if err := s.spawnNode(); err != nil {
		log.Printf("tray: restart failed: %v", err)
	}
	// Allow a moment for the node to listen, then refresh.
	time.AfterFunc(2*time.Second, s.refresh)
}

// spawnNode launches `mycelium-node start` as a child and tracks the
// command in s.child for later teardown.
func (s *supervisor) spawnNode() error {
	cmd := exec.Command(s.nodeBin, "start")
	if s.configPath != "" {
		cmd = exec.Command(s.nodeBin, "start", "--config", s.configPath)
	}
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		return err
	}
	s.child.Store(cmd)
	go func() {
		_ = cmd.Wait() // reap when it exits
	}()
	return nil
}

// =====================================================================
// helpers
// =====================================================================

// resolveNodeBinary picks the mycelium-node executable. Order of
// resolution: explicit --node-bin flag, mycelium-node next to this exe,
// platform install path, raw "mycelium-node" on PATH.
func resolveNodeBinary(explicit string) string {
	if explicit != "" {
		return explicit
	}
	exe, err := os.Executable()
	if err == nil {
		dir := filepath.Dir(exe)
		candidate := filepath.Join(dir, nodeBinName())
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	// Platform install dir.
	switch runtime.GOOS {
	case "windows":
		if appdata := os.Getenv("LOCALAPPDATA"); appdata != "" {
			c := filepath.Join(appdata, "Mycelium", nodeBinName())
			if _, err := os.Stat(c); err == nil {
				return c
			}
		}
	default:
		if home, _ := os.UserHomeDir(); home != "" {
			c := filepath.Join(home, ".local", "bin", nodeBinName())
			if _, err := os.Stat(c); err == nil {
				return c
			}
		}
		for _, c := range []string{"/usr/local/bin/" + nodeBinName(), "/opt/mycelium/bin/" + nodeBinName()} {
			if _, err := os.Stat(c); err == nil {
				return c
			}
		}
	}
	return nodeBinName() // PATH fallback
}

func nodeBinName() string {
	if runtime.GOOS == "windows" {
		return "mycelium-node.exe"
	}
	return "mycelium-node"
}

// loadOrInitConfig loads the node-config from path. If missing, it runs
// `mycelium-node init` on the fly so a first-time user installing only
// the tray app gets a working setup.
func loadOrInitConfig(path, bin string) (nodeconfig.NodeConfig, error) {
	cfg, err := nodeconfig.Load(path)
	if err == nil {
		return cfg, nil
	}
	if !os.IsNotExist(err) && !strings.Contains(err.Error(), "not found") {
		return nodeconfig.NodeConfig{}, err
	}
	args := []string{"init", "--force"}
	if path != "" {
		args = append(args, "--config", path)
	}
	if err := exec.Command(bin, args...).Run(); err != nil {
		return nodeconfig.NodeConfig{}, fmt.Errorf("mycelium-node init: %w", err)
	}
	return nodeconfig.Load(path)
}

// healthOK probes the local /health endpoint; true if the node is
// already running, false otherwise.
func healthOK(cfg nodeconfig.NodeConfig) bool {
	if cfg.Mesh.ListenPort == 0 {
		return false
	}
	url := "http://127.0.0.1:" + strconv.Itoa(cfg.Mesh.ListenPort) + "/health"
	client := &http.Client{Timeout: 1 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode == 200
}

// openBrowser launches the OS default browser at url.
func openBrowser(url string) error {
	switch runtime.GOOS {
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	case "darwin":
		return exec.Command("open", url).Start()
	default:
		return exec.Command("xdg-open", url).Start()
	}
}

// openBrowserApp launches the page in browser app-mode (borderless,
// looks like a native popup). Tries Chrome and Edge with --app=URL;
// falls back to the default browser.
func openBrowserApp(url string) error {
	app := "--app=" + url
	switch runtime.GOOS {
	case "windows":
		// Try Edge first (preinstalled on Toughbook 55 / Win 11
		// Enterprise), then Chrome, then default.
		for _, cand := range []string{
			`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
			`C:\Program Files\Google\Chrome\Application\chrome.exe`,
		} {
			if _, err := os.Stat(cand); err == nil {
				return exec.Command(cand, app).Start()
			}
		}
	case "darwin":
		// macOS: open -a "Google Chrome" --args --app=URL
		if _, err := exec.LookPath("open"); err == nil {
			return exec.Command("open", "-na", "Google Chrome", "--args", app).Start()
		}
	default:
		// Linux: try google-chrome / chromium / microsoft-edge.
		for _, prog := range []string{"google-chrome", "chromium", "microsoft-edge"} {
			if _, err := exec.LookPath(prog); err == nil {
				return exec.Command(prog, app).Start()
			}
		}
	}
	return openBrowser(url)
}

// playPanicSound plays a short distinctive sound to confirm the panic
// gesture fired. Operators in low-light or high-stress conditions may
// not be looking at the screen; the audio cue tells them the wipe is
// in progress. Best-effort: silently no-ops when the helper binary is
// unavailable.
func playPanicSound() {
	switch runtime.GOOS {
	case "windows":
		// Windows: SystemSounds.Hand (the "stop" sound). Distinct from
		// notification beeps so operators can recognize it.
		_ = exec.Command("powershell.exe", "-NoProfile", "-Command",
			"[System.Media.SystemSounds]::Hand.Play(); Start-Sleep -Milliseconds 400").Start()
	case "darwin":
		// macOS: built-in Sosumi alert at full volume.
		_ = exec.Command("afplay", "-v", "1.0", "/System/Library/Sounds/Sosumi.aiff").Start()
	default:
		// Linux: try paplay then aplay. Both ship in audio-stack defaults.
		for _, prog := range []string{"paplay", "aplay"} {
			if _, err := exec.LookPath(prog); err == nil {
				path := "/usr/share/sounds/freedesktop/stereo/dialog-warning.oga"
				if _, err := os.Stat(path); err != nil {
					path = "/usr/share/sounds/alsa/Front_Center.wav"
				}
				_ = exec.Command(prog, path).Start()
				return
			}
		}
	}
}

// setClipboard copies text to the OS clipboard via a native helper.
// Avoids a CGO dependency. On Windows uses powershell; on macOS pbcopy;
// on Linux xclip or wl-copy if present.
func setClipboard(text string) error {
	switch runtime.GOOS {
	case "windows":
		cmd := exec.Command("powershell.exe", "-NoProfile", "-Command", "$input | Set-Clipboard")
		cmd.Stdin = strings.NewReader(text)
		return cmd.Run()
	case "darwin":
		cmd := exec.Command("pbcopy")
		cmd.Stdin = strings.NewReader(text)
		return cmd.Run()
	default:
		// Try xclip, then wl-copy, then xsel.
		for _, prog := range []string{"xclip", "wl-copy", "xsel"} {
			if _, err := exec.LookPath(prog); err == nil {
				args := []string{}
				if prog == "xclip" {
					args = []string{"-selection", "clipboard"}
				}
				if prog == "xsel" {
					args = []string{"--clipboard", "--input"}
				}
				cmd := exec.Command(prog, args...)
				cmd.Stdin = strings.NewReader(text)
				return cmd.Run()
			}
		}
		return fmt.Errorf("no clipboard helper found (install xclip, wl-clipboard, or xsel)")
	}
}
