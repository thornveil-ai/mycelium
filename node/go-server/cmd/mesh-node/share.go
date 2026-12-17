// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jeranaias/mycelium/internal/nodeconfig"
)

// Share-link URI format. We use a custom scheme so OSes can register the
// mycelium-tray app as the handler later (Phase 2 of the UX work).
//
//   mycelium://<host>:<port>?node=<id>
//
// Examples:
//
//   mycelium://192.168.1.42:8092?node=node-041e7
//   mycelium://book-qkti9h07u5.local:8092?node=node-041e7
//   mycelium://107.3.175.139:59882?node=node-041e7    (public via STUN)
const shareScheme = "mycelium"

// shareCandidate is one row in the `share` command's output.
type shareCandidate struct {
	Label   string `json:"label"`   // "LAN", "Tailscale", "Hostname", "Loopback"
	Address string `json:"address"` // host:port
	URI     string `json:"uri"`     // mycelium://host:port?node=...
	Note    string `json:"note"`    // freeform context (e.g. "same Wi-Fi", "any device on tailnet")
}

// =====================================================================
// share
// =====================================================================

func runShare(args []string) error {
	fs := flag.NewFlagSet("share", flag.ContinueOnError)
	configPath := fs.String("config", "", "Path to node-config.yaml")
	all := fs.Bool("all", false, "Show every detected address instead of the best one")
	jsonOut := fs.Bool("json", false, "Emit JSON instead of human text")
	if err := fs.Parse(args); err != nil {
		return err
	}

	cfg, err := loadOrSuggestInit(*configPath)
	if err != nil {
		return err
	}

	candidates := collectShareCandidates(cfg)
	if len(candidates) == 0 {
		return fmt.Errorf("no shareable addresses detected; check your network interfaces")
	}

	if *jsonOut {
		enc := json.NewEncoder(io.Writer(stdout()))
		enc.SetIndent("", "  ")
		return enc.Encode(candidates)
	}

	printShare(candidates, *all)
	return nil
}

// collectShareCandidates enumerates non-loopback IPv4 addresses on the
// host plus the OS hostname, paired with the configured listen port.
// Order: Tailscale interfaces first (most likely to reach a friend),
// then LAN, then hostname, then loopback at the very end.
func collectShareCandidates(cfg nodeconfig.NodeConfig) []shareCandidate {
	port := cfg.Mesh.ListenPort
	nodeID := cfg.NodeID

	var (
		tailscale []shareCandidate
		lan       []shareCandidate
		host      []shareCandidate
		loopback  []shareCandidate
	)

	ifaces, _ := net.Interfaces()
	for _, ifi := range ifaces {
		if ifi.Flags&net.FlagUp == 0 {
			continue
		}
		isTS := isTailscaleInterface(ifi.Name)
		isLoop := ifi.Flags&net.FlagLoopback != 0
		addrs, _ := ifi.Addrs()
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipnet.IP.To4()
			if ip == nil {
				continue // IPv6 deferred to Phase B
			}
			cand := makeCandidate(ip.String(), port, nodeID)
			switch {
			case isTS:
				cand.Label = "Tailscale"
				cand.Note = "any device on the same tailnet"
				tailscale = append(tailscale, cand)
			case isLoop:
				cand.Label = "Loopback"
				cand.Note = "this machine only (testing two nodes locally)"
				loopback = append(loopback, cand)
			default:
				cand.Label = "LAN"
				cand.Note = "any device on the same Wi-Fi/Ethernet"
				lan = append(lan, cand)
			}
		}
	}

	// OS hostname (works when the friend's machine can resolve mDNS or
	// has the host in their hosts file).
	if hn := nodeconfig.HostnameOrFallback(); hn != "" && hn != "mycelium-node" {
		host = append(host, shareCandidate{
			Label:   "Hostname",
			Address: net.JoinHostPort(hn, strconv.Itoa(port)),
			URI:     buildShareURI(hn, port, nodeID),
			Note:    "if the other device can resolve this name (mDNS / hosts)",
		})
	}

	out := make([]shareCandidate, 0, len(tailscale)+len(lan)+len(host)+len(loopback))
	out = append(out, tailscale...)
	out = append(out, lan...)
	out = append(out, host...)
	out = append(out, loopback...)
	return out
}

// makeCandidate constructs a shareCandidate for a numeric IP + port.
func makeCandidate(ip string, port int, nodeID string) shareCandidate {
	return shareCandidate{
		Address: net.JoinHostPort(ip, strconv.Itoa(port)),
		URI:     buildShareURI(ip, port, nodeID),
	}
}

// buildShareURI assembles the mycelium:// URI for a given host+port+id.
func buildShareURI(host string, port int, nodeID string) string {
	u := url.URL{
		Scheme:   shareScheme,
		Host:     net.JoinHostPort(host, strconv.Itoa(port)),
		RawQuery: "node=" + url.QueryEscape(nodeID),
	}
	return u.String()
}

// isTailscaleInterface returns true for interfaces likely owned by
// Tailscale. Tailscale uses "tailscale*" or "Tailscale*" depending on
// platform; tun-style names are also common on Linux.
func isTailscaleInterface(name string) bool {
	lower := strings.ToLower(name)
	return strings.Contains(lower, "tailscale") || strings.HasPrefix(lower, "ts-")
}

// printShare writes the human-readable share table.
func printShare(c []shareCandidate, all bool) {
	w := stdout()
	fmt.Fprintln(w, "Share links for this node:")
	fmt.Fprintln(w)

	visible := c
	if !all {
		visible = bestFew(c)
	}

	for _, cand := range visible {
		fmt.Fprintf(w, "  [%s] %s\n", cand.Label, cand.URI)
		if cand.Note != "" {
			fmt.Fprintf(w, "         %s\n", cand.Note)
		}
		fmt.Fprintln(w)
	}

	if !all && len(c) > len(visible) {
		fmt.Fprintf(w, "  (%d more, re-run with --all to see every address)\n\n", len(c)-len(visible))
	}

	fmt.Fprintln(w, "Send one of these links to a friend. They run:")
	fmt.Fprintln(w, "  mycelium-node join <link>")
	fmt.Fprintln(w, "to add you as a peer.")
}

// bestFew returns the top candidates: the first Tailscale + first LAN +
// first Hostname (if present). Skips loopback unless nothing else exists.
func bestFew(c []shareCandidate) []shareCandidate {
	var out []shareCandidate
	pickedLabels := make(map[string]bool)
	for _, cand := range c {
		if cand.Label == "Loopback" {
			continue
		}
		if pickedLabels[cand.Label] {
			continue
		}
		pickedLabels[cand.Label] = true
		out = append(out, cand)
	}
	if len(out) == 0 && len(c) > 0 {
		// Fallback: nothing but loopback exists.
		out = append(out, c[0])
	}
	return out
}

// =====================================================================
// join
// =====================================================================

func runJoin(args []string) error {
	fs := flag.NewFlagSet("join", flag.ContinueOnError)
	configPath := fs.String("config", "", "Path to node-config.yaml")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: mycelium-node join <mycelium://host:port?node=id>")
	}
	link := fs.Arg(0)

	target, err := parseShareLink(link)
	if err != nil {
		return err
	}

	cfg, err := loadOrSuggestInit(*configPath)
	if err != nil {
		return err
	}

	// Refuse to peer with ourselves.
	if target.NodeID != "" && target.NodeID == cfg.NodeID {
		return fmt.Errorf("share link refers to this node (node_id=%s); ignored", cfg.NodeID)
	}

	// POST against the LOCAL node's /mesh/peers; the user is adding the
	// remote address into their own running node's registry. The local
	// node must be running.
	localBase := fmt.Sprintf("http://127.0.0.1:%d", cfg.Mesh.ListenPort)
	if err := postPeer(localBase, target.Address); err != nil {
		return fmt.Errorf("add peer to local node at %s: %w", localBase, err)
	}

	fmt.Fprintf(stdout(), "Added peer %s\n", target.Address)
	if target.NodeID != "" {
		fmt.Fprintf(stdout(), "Expected node_id: %s (will appear in /mesh/peers within ~30s after first health check)\n", target.NodeID)
	}
	return nil
}

// shareTarget is the parsed result of a mycelium:// link.
type shareTarget struct {
	Address string // host:port (suitable for POST /mesh/peers)
	NodeID  string // optional, from ?node= query
}

// parseShareLink parses a mycelium://host:port?node=id URI.
func parseShareLink(s string) (shareTarget, error) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, shareScheme+"://") {
		return shareTarget{}, fmt.Errorf("share link must start with %s://", shareScheme)
	}
	u, err := url.Parse(s)
	if err != nil {
		return shareTarget{}, fmt.Errorf("invalid share link: %w", err)
	}
	if u.Host == "" {
		return shareTarget{}, fmt.Errorf("share link missing host:port")
	}
	host := u.Hostname()
	port := u.Port()
	if port == "" {
		port = "8092"
	}
	return shareTarget{
		Address: net.JoinHostPort(host, port),
		NodeID:  u.Query().Get("node"),
	}, nil
}

// postPeer issues POST /mesh/peers against base with the given address.
func postPeer(base, address string) error {
	body, _ := json.Marshal(map[string]string{"address": address})
	req, err := http.NewRequest("POST", base+"/mesh/peers", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("status %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return nil
}

// stdout indirection makes it easy to capture in tests.
var stdoutOverride io.Writer
func stdout() io.Writer {
	if stdoutOverride != nil {
		return stdoutOverride
	}
	return io.Writer(stdoutWriter{})
}

type stdoutWriter struct{}
func (stdoutWriter) Write(p []byte) (int, error) { return fmt.Print(string(p)) }
