// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package main

import (
	"os"
	"strings"
	"testing"

	"github.com/jeranaias/mycelium/internal/nodeconfig"
)

func TestPreflightMonitor_PublishesOnFirstFailure(t *testing.T) {
	bus := NewFriendlyBus()
	ch, cancel := bus.Subscribe()
	defer cancel()

	// Config that will fail (no mesh secret, tactical mode requires it).
	dir := t.TempDir()
	t.Setenv("MYCELIUM_CONFIG", dir+"/node-config.yaml")
	cfg := nodeconfig.NodeConfig{
		NodeID:      "n", DisplayName: "d",
		Mesh:        nodeconfig.MeshConfig{Tactical: true},
		Backend:     nodeconfig.BackendConfig{URL: "http://localhost:8080"},
	}
	mon := newPreflightMonitor(cfg, nil, bus)
	mon.checkAndPublish()

	select {
	case e := <-ch:
		if e.Severity != "warn" {
			t.Errorf("severity=%q want warn", e.Severity)
		}
		if !strings.Contains(e.Title, "Pre-flight failure") {
			t.Errorf("title=%q", e.Title)
		}
	default:
		t.Fatal("expected a warn event on first failure, got nothing")
	}
}

func TestPreflightMonitor_NoSpamOnSubsequentFailures(t *testing.T) {
	bus := NewFriendlyBus()
	ch, cancel := bus.Subscribe()
	defer cancel()

	dir := t.TempDir()
	t.Setenv("MYCELIUM_CONFIG", dir+"/node-config.yaml")
	cfg := nodeconfig.NodeConfig{
		NodeID:      "n", DisplayName: "d",
		Mesh:        nodeconfig.MeshConfig{Tactical: true},
		Backend:     nodeconfig.BackendConfig{URL: "http://localhost:8080"},
	}
	mon := newPreflightMonitor(cfg, nil, bus)

	for i := 0; i < 3; i++ {
		mon.checkAndPublish()
	}

	count := 0
	for {
		select {
		case <-ch:
			count++
		default:
			if count != 1 {
				t.Errorf("expected exactly 1 publish across 3 checks, got %d", count)
			}
			return
		}
	}
}

func TestPreflightMonitor_PublishesClearOnRecover(t *testing.T) {
	bus := NewFriendlyBus()
	ch, cancel := bus.Subscribe()
	defer cancel()

	dir := t.TempDir()
	t.Setenv("MYCELIUM_CONFIG", dir+"/node-config.yaml")
	// Drop in everything needed for the "ready" state: mesh-secret +
	// peers.yaml + tls/cert.pem (computeSetupView checks for files
	// under filepath.Dir(nodeconfig.DefaultPath())).
	if err := os.WriteFile(dir+"/mesh-secret", []byte("x"), 0o400); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir+"/peers.yaml", []byte("peers: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir+"/tls", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir+"/tls/cert.pem", []byte("CERT"), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := nodeconfig.NodeConfig{
		NodeID:      "n", DisplayName: "d",
		Mesh:        nodeconfig.MeshConfig{Tactical: true},
		Backend:     nodeconfig.BackendConfig{URL: "http://localhost:8080"},
	}
	mon := newPreflightMonitor(cfg, nil, bus)
	// Manually set the previous-state flag to "not-ready" so the
	// next check is a transition, not a first-check.
	mon.state.Store(2)
	mon.checkAndPublish()

	select {
	case e := <-ch:
		if e.Severity != "info" {
			t.Errorf("recovery event severity=%q want info", e.Severity)
		}
		if !strings.Contains(e.Title, "all green") {
			t.Errorf("recovery title=%q", e.Title)
		}
	default:
		t.Fatal("expected info event on transition not-ready -> ready")
	}
}

func TestPreflightMonitor_JoinComma(t *testing.T) {
	cases := map[string]string{
		"":                     "",
		"a":                    "a",
		"a,b":                  "a, b",
		"alpha,beta,gamma":     "alpha, beta, gamma",
	}
	for in, want := range cases {
		var s []string
		if in != "" {
			s = strings.Split(in, ",")
		}
		got := joinComma(s)
		if got != want {
			t.Errorf("joinComma(%v)=%q want %q", s, got, want)
		}
	}
}
