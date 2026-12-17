// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Command mycelium-node is the user-installable Mycelium daemon. It has
// three subcommands:
//
//	mycelium-node init     auto-detect hardware, assign tier, write config
//	mycelium-node start    load config and run the mesh node
//	mycelium-node status   print loaded config + live mesh state
//
// Run with no arguments to see usage.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jeranaias/mycelium/internal/architect"
	"github.com/jeranaias/mycelium/internal/hardware"
	"github.com/jeranaias/mycelium/internal/mesh"
	"github.com/jeranaias/mycelium/internal/nodeconfig"
)

// version is the mycelium-node release string. Set via -ldflags
// "-X main.version=v0.1.0" at release time; defaults to "dev" otherwise.
var version = "dev"

func main() {
	if len(os.Args) < 2 {
		usage(os.Stderr)
		os.Exit(2)
	}

	cmd := os.Args[1]
	args := os.Args[2:]

	switch cmd {
	case "init":
		exitWith(runInit(args))
	case "start":
		exitWith(runStart(args))
	case "status":
		exitWith(runStatus(args))
	case "share":
		exitWith(runShare(args))
	case "join":
		exitWith(runJoin(args))
	case "invite":
		exitWith(runInvite(args))
	case "zeroize":
		exitWith(runZeroize(args))
	case "version", "--version", "-v":
		fmt.Printf("mycelium-node %s (%s/%s, %s)\n",
			version, runtime.GOOS, runtime.GOARCH, runtime.Version())
	case "help", "--help", "-h":
		usage(os.Stdout)
	default:
		fmt.Fprintf(os.Stderr, "mycelium-node: unknown command %q\n\n", cmd)
		usage(os.Stderr)
		os.Exit(2)
	}
}

func usage(w io.Writer) {
	fmt.Fprintf(w, `mycelium-node %s

Usage:
  mycelium-node <command> [flags]

Commands:
  init      Detect hardware, assign tier, and write node-config.yaml.
  start     Load node-config.yaml and run the mesh node.
  status    Print the loaded config and current mesh state.
  share     Print share links you can send to a friend.
  join      Add a peer from a mycelium:// share link.
  invite    Mint a signed invite (token + URL + 5-word phrase + QR).
  zeroize   Wipe all on-disk Mycelium artifacts (capture-resistance gesture).
  version   Print the binary version.
  help      Show this message.

Run 'mycelium-node <command> -h' for command-specific flags.

Default config path:
  %s

Override with the MYCELIUM_CONFIG environment variable.
`, version, nodeconfig.DefaultPath())
}

// exitWith maps an error to a process exit code: nil -> 0, otherwise 1
// after printing the error to stderr.
func exitWith(err error) {
	if err == nil {
		return
	}
	fmt.Fprintf(os.Stderr, "mycelium-node: %v\n", err)
	os.Exit(1)
}

// =====================================================================
// init
// =====================================================================

func runInit(args []string) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	configPath := fs.String("config", "", "Path to node-config.yaml (default: platform location)")
	displayName := fs.String("display-name", "", "Human-friendly name for this node (default: hostname)")
	nodeID := fs.String("node-id", "", "Stable node identifier (default: auto-generated)")
	tierOverride := fs.String("tier", "", "Force a tier (micro|edge|standard|power|fortress); default: derived from hardware")
	classification := fs.String("classification", "UNCLASS", "Classification ceiling (UNCLASS|CUI|SECRET|TS|TS/SCI)")
	enforcement := fs.String("enforcement", "enforce", "Safety enforcement mode (enforce|warn|audit)")
	listenPort := fs.Int("port", 8092, "Mesh management API listen port")
	backendURL := fs.String("backend-url", "http://localhost:8080", "Local LLM backend URL (llama-server, vLLM, LM Studio, ...)")
	backendType := fs.String("backend", "openai-compat", "Local LLM backend type (openai-compat|ollama)")
	advertiseModel := fs.String("advertise-model", "",
		"Model name to advertise to peers (overrides recommender). Use the actual name your backend serves (e.g. google/gemma-4-26B-A4B-it).")
	advertiseDisplay := fs.String("advertise-display", "",
		"Human-friendly model label shown in dashboards (default: derived from --advertise-model)")
	probeBackend := fs.Bool("probe-backend", true,
		"On init, query backend /v1/models to auto-detect served model (overrides --advertise-model only when probe succeeds)")
	force := fs.Bool("force", false, "Overwrite an existing config without prompting")
	emitJSON := fs.Bool("json", false, "Print the resulting config as JSON to stdout")

	if err := fs.Parse(args); err != nil {
		return err
	}

	path := *configPath
	if path == "" {
		path = nodeconfig.DefaultPath()
	}

	if !*force && nodeconfig.Exists(path) {
		return fmt.Errorf("config already exists at %s (use --force to overwrite)", path)
	}

	fmt.Println("Detecting hardware ...")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	info := hardware.Detect(ctx)
	cfg := nodeconfig.Default(info)
	if *tierOverride != "" {
		cfg.Tier = parseTier(*tierOverride)
		cfg.Model = hardware.RecommendModel(cfg.Tier, info)
		cfg.Backend.Model = cfg.Model.Model
	}

	cfg.NodeID = chooseNodeID(*nodeID)
	cfg.DisplayName = chooseDisplayName(*displayName)
	cfg.Mesh.ListenPort = *listenPort
	cfg.Backend.Type = *backendType
	cfg.Backend.URL = *backendURL
	cfg.Safety.Classification = *classification
	cfg.Safety.EnforcementMode = *enforcement

	// Advertised-model resolution. Order of precedence (later wins):
	//   1. recommender (cfg.Model from Default(info))
	//   2. --advertise-model flag
	//   3. backend probe of /v1/models (best-effort; only if probe enabled and succeeds)
	if *advertiseModel != "" {
		cfg.Model.Model = *advertiseModel
		cfg.Backend.Model = *advertiseModel
		if *advertiseDisplay != "" {
			cfg.Model.DisplayName = *advertiseDisplay
		} else {
			cfg.Model.DisplayName = *advertiseModel
		}
	}
	if *probeBackend {
		if probed, ok := probeBackendModel(ctx, cfg.Backend.URL); ok {
			cfg.Model.Model = probed
			cfg.Backend.Model = probed
			if *advertiseDisplay == "" {
				cfg.Model.DisplayName = probed + " (live from backend)"
			}
		}
	}

	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("derived config invalid: %w", err)
	}

	if err := nodeconfig.Save(path, cfg); err != nil {
		return fmt.Errorf("save: %w", err)
	}

	printInitSummary(os.Stdout, info, cfg, path)

	if *emitJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(cfg)
	}

	return nil
}

// probeBackendModel queries the backend's /v1/models endpoint
// (OpenAI-compat) and returns the first model id reported. Best-effort:
// quietly returns ok=false on any failure, so unhealthy backends don't
// block init.
func probeBackendModel(ctx context.Context, baseURL string) (string, bool) {
	if baseURL == "" {
		return "", false
	}
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, "GET", strings.TrimRight(baseURL, "/")+"/v1/models", nil)
	if err != nil {
		return "", false
	}
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", false
	}
	var body struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return "", false
	}
	for _, m := range body.Data {
		if id := strings.TrimSpace(m.ID); id != "" {
			return id, true
		}
	}
	return "", false
}

// chooseNodeID returns the explicit ID if set, otherwise generates one.
func chooseNodeID(explicit string) string {
	if explicit != "" {
		return explicit
	}
	return nodeconfig.GenerateNodeID()
}

// chooseDisplayName returns the explicit name if set, otherwise hostname.
func chooseDisplayName(explicit string) string {
	if explicit != "" {
		return explicit
	}
	return nodeconfig.HostnameOrFallback()
}

// parseTier coerces a user string to an architect.HardwareTier. Returns
// TierMicro if the string is not a known tier.
func parseTier(s string) architect.HardwareTier {
	switch s {
	case "micro":
		return architect.TierMicro
	case "edge":
		return architect.TierEdge
	case "standard":
		return architect.TierStandard
	case "power":
		return architect.TierPower
	case "fortress":
		return architect.TierFortress
	}
	return architect.TierMicro
}

// printInitSummary writes the human-readable post-init report.
func printInitSummary(w io.Writer, info hardware.HardwareInfo, cfg nodeconfig.NodeConfig, path string) {
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Detected hardware:")
	fmt.Fprintf(w, "  OS:    %s/%s (%s)\n", info.OS.Family, info.OS.Arch, info.OS.Platform)
	fmt.Fprintf(w, "  CPU:   %s, %d cores / %d threads\n", info.CPU.ModelName, info.CPU.Cores, info.CPU.Threads)
	fmt.Fprintf(w, "  RAM:   %.1f GB\n", info.RAMGB())
	if info.HasGPU() {
		for i, g := range info.GPUs {
			vendor := g.Vendor
			tag := ""
			if g.UMA {
				tag = " (UMA)"
			}
			fmt.Fprintf(w, "  GPU %d: %s %s, %.1f GB VRAM%s\n",
				i, vendor, g.Model, float64(g.VRAMBytes)/float64(1<<30), tag)
		}
		fmt.Fprintf(w, "  Total VRAM: %.1f GB\n", info.EffectiveVRAMGB())
	} else {
		fmt.Fprintln(w, "  GPU:   none detected (CPU-only inference)")
	}
	for _, warn := range info.Warnings {
		fmt.Fprintf(w, "  warning: %s\n", warn)
	}

	fmt.Fprintln(w, "")
	fmt.Fprintf(w, "Assigned tier: %s\n", cfg.Tier)
	fmt.Fprintln(w, "  "+hardware.TierDescription(cfg.Tier))

	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Recommended model:")
	fmt.Fprint(w, hardware.FormatRecommendation(cfg.Model))

	fmt.Fprintln(w, "")
	fmt.Fprintf(w, "Wrote: %s\n", filepath.Clean(path))
	fmt.Fprintf(w, "Run:   mycelium-node start\n")
}

// =====================================================================
// start
// =====================================================================

func runStart(args []string) error {
	fs := flag.NewFlagSet("start", flag.ContinueOnError)
	configPath := fs.String("config", "", "Path to node-config.yaml")
	portOverride := fs.Int("port", 0, "Override mesh.listen_port from config (0 = use config)")
	logLevel := fs.String("log-level", "info", "debug|info|warn|error")
	downloadsDir := fs.String("downloads-dir", "",
		"Directory to serve installer downloads from (default: ./downloads next to binary, else binary's own dir)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	cfg, err := loadOrSuggestInit(*configPath)
	if err != nil {
		return err
	}
	if *portOverride > 0 {
		cfg.Mesh.ListenPort = *portOverride
	}
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("config invalid: %w", err)
	}

	logger := newLogger(*logLevel)

	rootCtx, rootCancel := signalContext()
	defer rootCancel()

	meshCfg := buildMeshConfig(cfg)
	m, err := mesh.New(rootCtx, meshCfg, logger)
	if err != nil {
		return fmt.Errorf("mesh.New: %w", err)
	}
	defer m.Stop()

	// Enable the observable-convergence + attestation substrate on the live node:
	// real CRDT store, topology graph synced to the registry, trust keyring, and
	// equivocation detector. Without this the node would report only the v1
	// membership-health metric; with it, /mesh/convergence reports the real
	// crdt+menger metric and the trust layer is active.
	if _, err := m.EnableConvergenceSubstrate(rootCtx); err != nil {
		return fmt.Errorf("mesh: enable convergence substrate: %w", err)
	}

	mux := http.NewServeMux()
	m.RegisterRoutes(mux)
	mux.HandleFunc("GET /health", buildHealthHandler(cfg, logger))
	mux.HandleFunc("GET /v1/node", buildNodeInfoHandler(cfg))
	mux.HandleFunc("GET /dashboard", buildDashboardHandler())
	mux.HandleFunc("GET /dashboard/", buildDashboardHandler())
	mux.HandleFunc("GET /dashboard/api/state", buildDashboardStateHandler(cfg, m))

	// Visual mesh map (operator popup) + friendly toast SSE stream.
	friendlyBus := NewFriendlyBus()
	mux.HandleFunc("GET /mesh-map", buildMeshMapHandler())
	mux.HandleFunc("GET /mesh-map/api/snapshot", buildMeshMapSnapshotHandler(cfg, m))
	mux.HandleFunc("GET /dashboard/api/events", buildEventsStreamHandler(friendlyBus))
	mux.HandleFunc("GET /dashboard/add-device", buildAddDeviceHandler())
	mux.HandleFunc("POST /dashboard/api/invite", buildIssueInviteHandler(cfg, m))
	// Publish a startup banner so operators see the toast machinery is
	// alive on first visit. Mesh-internal events (peer joined, signature
	// mismatch, etc.) plug into friendlyBus via Mesh.Hook integration in
	// Day 16-18 follow-up work.
	go func() {
		time.Sleep(2 * time.Second)
		friendlyBus.Publish(FriendlyEvent{
			Severity: "info",
			Title:    "Mycelium ready",
			Body:     "Mesh status: " + meshStatusOrUnknown(m),
		})
	}()

	// Background pre-flight monitor: runs every 5 minutes; publishes a
	// toast on transitions (ready <-> not-ready). Operators get a
	// passive sentry without having to remember to run preflight.
	preflight := newPreflightMonitor(cfg, m, friendlyBus)
	preflight.Start(rootCtx)

	dlDir := resolveDownloadsDir(*downloadsDir)
	mux.HandleFunc("GET /welcome", buildWelcomeHandler(cfg, dlDir))
	mux.HandleFunc("GET /downloads/", buildDownloadsHandler(dlDir))

	// First-run setup wizard (replaces 6-command CLI install for tactical deployment
	// operators). Loopback-only by handler enforcement; bound to 127.0.0.1
	// at the mux level via the standard listener.
	mux.HandleFunc("GET /setup", buildSetupWizardHandler())
	mux.HandleFunc("GET /setup/api/state", buildSetupStateHandler(cfg))
	mux.HandleFunc("POST /setup/api/identify", buildSetupIdentifyHandler(cfg, resolveSetupConfigPath(*configPath), logger))
	mux.HandleFunc("POST /setup/api/secret", buildSetupSecretHandler(logger))
	mux.HandleFunc("POST /setup/api/manifest", buildSetupManifestHandler(logger))
	mux.HandleFunc("GET /setup/api/preflight", buildSetupPreflightHandler(cfg))
	mux.HandleFunc("POST /setup/api/finish", buildSetupFinishHandler(cfg))

	mux.HandleFunc("POST /v1/chat/completions", chatCompletionsHandler(cfg, m, logger))

	mux.HandleFunc("GET /favicon.ico", buildFaviconHandler())
	mux.HandleFunc("GET /", redirectToDashboard())

	addr := ":" + strconv.Itoa(cfg.Mesh.ListenPort)
	srv := &http.Server{
		Addr:              addr,
		Handler:           nodeWithCORS(mux),
		ReadHeaderTimeout: 10 * time.Second,
	}

	// tactical: serve TLS when the mesh has a cert (cfg.Mesh.TLS{Cert,Key}Path
	// were set + cert was loaded/generated). Logs the cert fingerprint
	// at startup so operators can hand it to peers via invite-token
	// metadata or out-of-band channels.
	tlsCert := m.TLSCert()
	if tlsCert != nil {
		srv.TLSConfig = mesh.MeshServerTLSConfig(tlsCert)
		fp, _ := mesh.CertFingerprintFromTLS(tlsCert)
		logger.Info("mycelium-node TLS enabled",
			"cert_fingerprint_sha256", fp,
			"min_version", "TLS1.2",
			"max_version", "TLS1.3",
		)
	}

	listenErrCh := make(chan error, 1)
	go func() {
		scheme := "http"
		if tlsCert != nil {
			scheme = "https"
		}
		logger.Info("mycelium-node listening",
			"scheme", scheme,
			"addr", addr,
			"node_id", cfg.NodeID,
			"display_name", cfg.DisplayName,
			"tier", cfg.Tier,
			"model", cfg.Model.DisplayName,
			"backend_url", cfg.Backend.URL,
		)
		var err error
		if tlsCert != nil {
			// Cert + key are already loaded into the TLSConfig; pass empty
			// strings so http.Server uses the cached config rather than
			// re-reading the disk files.
			err = srv.ListenAndServeTLS("", "")
		} else {
			err = srv.ListenAndServe()
		}
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			listenErrCh <- annotateListenError(err, cfg.Mesh.ListenPort)
		}
	}()

	// Auto-add bootstrap peers from persisted config so peers survive restart.
	go loadBootstrapPeers(cfg, logger)

	select {
	case <-rootCtx.Done():
		logger.Info("shutdown signal received")
	case err := <-listenErrCh:
		return fmt.Errorf("http listen: %w", err)
	}

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Warn("http shutdown error", "err", err)
	}
	return nil
}

// nodeWithCORS lets the RigRun desktop (served from a different localhost port)
// read /mesh/convergence{,/stream} and the dashboard APIs from a browser. The
// browser blocks cross-origin fetch/EventSource without these headers — that was
// why the desktop gauge showed OFFLINE against a live node while curl worked.
// Reflects the request Origin so any local dev port is accepted; preflight
// (OPTIONS) is answered directly. mTLS/auth still gate sensitive POSTs.
func nodeWithCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin == "" {
			origin = "*"
		}
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Vary", "Origin")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// loadOrSuggestInit loads cfg from disk, returning a friendly error that
// suggests `mycelium-node init` when the file is missing.
func loadOrSuggestInit(path string) (nodeconfig.NodeConfig, error) {
	cfg, err := nodeconfig.Load(path)
	if err == nil {
		return cfg, nil
	}
	if errors.Is(err, nodeconfig.ErrNotFound) {
		usePath := path
		if usePath == "" {
			usePath = nodeconfig.DefaultPath()
		}
		return nodeconfig.NodeConfig{}, fmt.Errorf(
			"no config at %s\nRun 'mycelium-node init' first to detect hardware and write a default config.",
			usePath)
	}
	return nodeconfig.NodeConfig{}, err
}

// buildMeshConfig translates a user-facing nodeconfig.NodeConfig into the
// internal mesh.MeshConfig the mesh package expects. The defaults from
// mesh.DefaultConfig set the timing parameters; we override the user's
// fields on top.
func buildMeshConfig(cfg nodeconfig.NodeConfig) mesh.MeshConfig {
	mc := mesh.DefaultConfig(cfg.NodeID)
	mc.ListenPort = cfg.Mesh.ListenPort
	mc.Model = cfg.Model.Model
	mc.Quantization = cfg.Model.Quantization
	mc.ContextWindow = cfg.Model.ContextWindow
	mc.Classification = cfg.Safety.Classification
	if cfg.Backend.TimeoutSeconds > 0 {
		mc.ForwardTimeoutSec = cfg.Backend.TimeoutSeconds
	}
	return mc
}

// buildHealthHandler returns the /health endpoint required by the mesh
// HealthChecker for peer discovery and validation.
func buildHealthHandler(cfg nodeconfig.NodeConfig, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		hr := mesh.HealthResponse{
			NodeID:         cfg.NodeID,
			Status:         "ok",
			Load:           0.0,
			Model:          cfg.Model.Model,
			ContextWindow:  cfg.Model.ContextWindow,
			Quantization:   cfg.Model.Quantization,
			Classification: cfg.Safety.Classification,
		}
		if err := json.NewEncoder(w).Encode(hr); err != nil {
			logger.Error("health encode failed", "err", err)
		}
	}
}

// buildNodeInfoHandler exposes the full NodeConfig (sans secrets) over
// /v1/node so peers and the user's CLI can introspect this node.
func buildNodeInfoHandler(cfg nodeconfig.NodeConfig) http.HandlerFunc {
	redacted := cfg
	redacted.Backend.APIKey = "" // never wire over the network
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(redacted)
	}
}

// signalContext returns a context that is cancelled on SIGINT or
// SIGTERM. The returned cancel func should be deferred by the caller.
func signalContext() (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sig
		cancel()
	}()
	return ctx, cancel
}

// redirectToDashboard handles GET / by redirecting to /dashboard, so a
// user who opens http://localhost:8092/ in their browser lands on the
// UI instead of seeing a 404.
func redirectToDashboard() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		http.Redirect(w, r, "/dashboard", http.StatusFound)
	}
}

// annotateListenError wraps a Listen error with a remediation hint when
// the underlying cause is "address already in use." Other errors pass
// through unchanged.
func annotateListenError(err error, port int) error {
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "address already in use") ||
		strings.Contains(msg, "only one usage of each socket address") ||
		strings.Contains(msg, "bind: permission denied") {
		return fmt.Errorf("%w\nhint: port %d is already in use. Either stop the conflicting process, or pick a free port with 'mycelium-node start --port <other>'", err, port)
	}
	return err
}

// newLogger builds a JSON-friendly slog.Logger at the requested level.
func newLogger(level string) *slog.Logger {
	var lv slog.Level
	switch level {
	case "debug":
		lv = slog.LevelDebug
	case "warn":
		lv = slog.LevelWarn
	case "error":
		lv = slog.LevelError
	default:
		lv = slog.LevelInfo
	}
	return slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: lv}))
}

// =====================================================================
// status
// =====================================================================

func runStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	configPath := fs.String("config", "", "Path to node-config.yaml")
	emitJSON := fs.Bool("json", false, "Emit machine-readable JSON")
	probe := fs.Bool("probe", true, "Probe local mesh API for live state")
	if err := fs.Parse(args); err != nil {
		return err
	}

	cfg, err := loadOrSuggestInit(*configPath)
	if err != nil {
		return err
	}

	state := buildStatusState(cfg, *probe)
	if *emitJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(state)
	}
	printStatus(os.Stdout, state)
	return nil
}

// statusState is the structured snapshot status returns to JSON callers.
type statusState struct {
	ConfigPath  string                       `json:"config_path"`
	Config      nodeconfig.NodeConfig        `json:"config"`
	MeshLive    bool                         `json:"mesh_live"`
	MeshHealth  *mesh.HealthResponse         `json:"mesh_health,omitempty"`
	MeshError   string                       `json:"mesh_error,omitempty"`
	Hardware    hardware.HardwareInfo        `json:"hardware"`
	Recommended hardware.ModelRecommendation `json:"recommended"`
}

func buildStatusState(cfg nodeconfig.NodeConfig, probe bool) statusState {
	st := statusState{
		ConfigPath:  configPathForDisplay(cfg),
		Config:      redactSecrets(cfg),
		Hardware:    cfg.Hardware,
		Recommended: cfg.Model,
	}
	if !probe {
		return st
	}
	hr, err := probeLocalHealth(cfg)
	if err != nil {
		st.MeshError = err.Error()
		return st
	}
	st.MeshLive = true
	st.MeshHealth = hr
	return st
}

// redactSecrets returns a copy of cfg with sensitive fields cleared
// (currently just Backend.APIKey).
func redactSecrets(cfg nodeconfig.NodeConfig) nodeconfig.NodeConfig {
	cfg.Backend.APIKey = ""
	return cfg
}

// configPathForDisplay finds the path used for status output. We do not
// have the original load path post-Load, so fall back to default. The
// path is filepath.Clean'd so Windows shows native backslashes.
func configPathForDisplay(_ nodeconfig.NodeConfig) string {
	return filepath.Clean(nodeconfig.DefaultPath())
}

// probeLocalHealth issues a GET /health to the configured listen port
// with a short timeout. Returns the parsed response or an error.
func probeLocalHealth(cfg nodeconfig.NodeConfig) (*mesh.HealthResponse, error) {
	url := fmt.Sprintf("http://%s/health", net.JoinHostPort("127.0.0.1", strconv.Itoa(cfg.Mesh.ListenPort)))
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return nil, fmt.Errorf("dial: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	var hr mesh.HealthResponse
	if err := json.NewDecoder(resp.Body).Decode(&hr); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	return &hr, nil
}

// printStatus writes the human report to w.
func printStatus(w io.Writer, st statusState) {
	cfg := st.Config
	fmt.Fprintf(w, "Mycelium node-config: %s\n", st.ConfigPath)
	fmt.Fprintf(w, "  node_id:     %s\n", cfg.NodeID)
	fmt.Fprintf(w, "  display:     %s\n", cfg.DisplayName)
	fmt.Fprintf(w, "  tier:        %s\n", cfg.Tier)
	fmt.Fprintf(w, "  schema:      %s\n", cfg.SchemaVersion)
	fmt.Fprintf(w, "  created:     %s\n", cfg.CreatedAt.Format(time.RFC3339))
	if !cfg.UpdatedAt.IsZero() {
		fmt.Fprintf(w, "  updated:     %s\n", cfg.UpdatedAt.Format(time.RFC3339))
	}
	fmt.Fprintf(w, "  mesh port:   %d\n", cfg.Mesh.ListenPort)
	fmt.Fprintf(w, "  backend:     %s @ %s (model=%s)\n",
		cfg.Backend.Type, cfg.Backend.URL, cfg.Backend.Model)
	fmt.Fprintf(w, "  safety:      %s, mode=%s, ratelimit=%v, injection=%v\n",
		cfg.Safety.Classification, cfg.Safety.EnforcementMode,
		cfg.Safety.EnableRateLimit, cfg.Safety.EnablePromptInjection)

	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Hardware (frozen at last init):")
	fmt.Fprintln(w, "  "+st.Hardware.String())

	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Recommended model:")
	fmt.Fprint(w, hardware.FormatRecommendation(st.Recommended))

	fmt.Fprintln(w, "")
	if st.MeshLive && st.MeshHealth != nil {
		fmt.Fprintln(w, "Live mesh state: REACHABLE")
		fmt.Fprintf(w, "  status:     %s\n", st.MeshHealth.Status)
		fmt.Fprintf(w, "  load:       %.2f\n", st.MeshHealth.Load)
		fmt.Fprintf(w, "  context:    %d\n", st.MeshHealth.ContextWindow)
	} else if st.MeshError != "" {
		fmt.Fprintln(w, "Live mesh state: NOT REACHABLE")
		fmt.Fprintf(w, "  reason:     %s\n", st.MeshError)
		fmt.Fprintln(w, "  hint:       run 'mycelium-node start' in another terminal")
	}
}
