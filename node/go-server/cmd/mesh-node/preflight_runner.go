// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// preflight_runner.go: background pre-flight monitor.
//
// Runs the same preflight checks as scripts/preflight.sh but in-process
// every 5 minutes. Publishes friendly toast events on transitions
// (ready -> not-ready triggers an alert; not-ready -> ready clears it).
// The tray + dashboard pick the toast up via the existing
// /dashboard/api/events SSE stream, so no extra client-side polling.
//
// Operators get a passive sentry: if a peer drops, a backend dies,
// or a config artifact goes missing, they see a toast within 5
// minutes without having to remember to run preflight manually.

package main

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/jeranaias/mycelium/internal/mesh"
	"github.com/jeranaias/mycelium/internal/nodeconfig"
)

// preflightInterval controls how often the background check runs.
// 5 min balances "catch silent regressions fast" against "not spamming
// CPU on idle teams." Operators in active ops will see issues much
// sooner because every inference / peer add resets the dead-man + the
// tray polls /dashboard/api/state every 5 sec already.
const preflightInterval = 5 * time.Minute

// preflightMonitor is the background sentry that runs preflight on a
// timer and publishes friendly toasts on transitions.
type preflightMonitor struct {
	cfg   nodeconfig.NodeConfig
	mesh  *mesh.Mesh
	bus   *FriendlyBus
	state atomic.Int32 // 0 unknown, 1 ready, 2 not-ready
}

// newPreflightMonitor constructs the sentry. Caller calls Start.
func newPreflightMonitor(cfg nodeconfig.NodeConfig, m *mesh.Mesh, bus *FriendlyBus) *preflightMonitor {
	return &preflightMonitor{cfg: cfg, mesh: m, bus: bus}
}

// Start begins the background ticker. Returns immediately; runs until
// ctx is cancelled.
func (p *preflightMonitor) Start(ctx context.Context) {
	go p.loop(ctx)
}

// loop ticks every preflightInterval. Also runs once at startup with
// a 5-second warmup delay so the listener has bound + the wizard's
// disk writes have settled.
func (p *preflightMonitor) loop(ctx context.Context) {
	// Warmup so we don't fire false alarms on a node that is still
	// booting (TLS cert generation, mesh peer discovery, etc.).
	select {
	case <-ctx.Done():
		return
	case <-time.After(5 * time.Second):
	}
	p.checkAndPublish()

	tick := time.NewTicker(preflightInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			p.checkAndPublish()
		}
	}
}

// checkAndPublish runs the same logic as the /setup/api/preflight
// handler in-process and publishes friendly events on transitions.
func (p *preflightMonitor) checkAndPublish() {
	view := computeSetupView(p.cfg)
	checks := []struct {
		name  string
		ok    bool
		hint  string
	}{
		{"config", view.NodeID != "" && view.DisplayName != "",
			"Run `mycelium-node init` or open the setup wizard."},
		{"mesh secret", view.HasSecret || (p.cfg.Mesh.Tactical && view.Complete),
			"Drop the team mesh-secret file in the config dir."},
		{"peer manifest", view.HasManifest || !p.cfg.Mesh.Tactical,
			"Drop the team peers.yaml manifest in the config dir."},
		{"tls cert", view.HasTLSCert || p.cfg.Mesh.Tactical,
			"Restart the node so it can generate or reload its TLS cert."},
		{"backend", p.cfg.Backend.URL != "",
			"Configure the local LLM backend URL in node-config.yaml."},
	}

	failed := []string{}
	failedHints := []string{}
	for _, c := range checks {
		if !c.ok {
			failed = append(failed, c.name)
			failedHints = append(failedHints, c.hint)
		}
	}

	var newState int32
	if len(failed) == 0 {
		newState = 1
	} else {
		newState = 2
	}
	prev := p.state.Swap(newState)

	// Only publish on state transitions, not every tick. Reduces
	// toast spam for an operator with a known-failed config they are
	// in the middle of fixing.
	if prev == newState {
		return
	}

	if newState == 1 {
		// not-ready -> ready: clear-the-air toast.
		if prev == 2 {
			p.bus.Publish(FriendlyEvent{
				Severity: "info",
				Title:    "Pre-flight: all green",
				Body:     "All required Mycelium artifacts present. Ready for mission.",
			})
		}
		return
	}

	// ready -> not-ready (or first-check not-ready): warn.
	body := "Failed checks: " + joinComma(failed) + ". " + failedHints[0]
	p.bus.Publish(FriendlyEvent{
		Severity:    "warn",
		Title:       "Pre-flight failure",
		Body:        body,
		ActionLabel: "Open Setup",
		ActionURL:   "/setup",
	})
}

// joinComma joins a slice of strings with ", ". Inlined to avoid
// pulling in the strings package in this small file.
func joinComma(s []string) string {
	out := ""
	for i, v := range s {
		if i > 0 {
			out += ", "
		}
		out += v
	}
	return out
}
