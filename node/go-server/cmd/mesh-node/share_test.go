// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package main

import (
	"strings"
	"testing"
)

func TestBuildShareURI_RoundTrip(t *testing.T) {
	uri := buildShareURI("192.168.1.42", 8092, "node-abcde")
	want := "mycelium://192.168.1.42:8092?node=node-abcde"
	if uri != want {
		t.Fatalf("got %q want %q", uri, want)
	}
	tgt, err := parseShareLink(uri)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if tgt.Address != "192.168.1.42:8092" {
		t.Errorf("Address = %q", tgt.Address)
	}
	if tgt.NodeID != "node-abcde" {
		t.Errorf("NodeID = %q", tgt.NodeID)
	}
}

func TestParseShareLink_RejectsBadScheme(t *testing.T) {
	cases := []string{
		"http://1.2.3.4:8092",
		"1.2.3.4:8092",
		"",
		"mycelium:hostonly",
	}
	for _, c := range cases {
		if _, err := parseShareLink(c); err == nil {
			t.Errorf("parseShareLink(%q) expected error, got nil", c)
		}
	}
}

func TestParseShareLink_DefaultsPortWhenMissing(t *testing.T) {
	tgt, err := parseShareLink("mycelium://1.2.3.4")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if tgt.Address != "1.2.3.4:8092" {
		t.Errorf("expected default port 8092, got %s", tgt.Address)
	}
}

func TestParseShareLink_NodeIDOptional(t *testing.T) {
	tgt, err := parseShareLink("mycelium://1.2.3.4:8092")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if tgt.NodeID != "" {
		t.Errorf("expected empty NodeID, got %q", tgt.NodeID)
	}
}

func TestIsTailscaleInterface(t *testing.T) {
	cases := map[string]bool{
		"Tailscale":          true,
		"tailscale0":         true,
		"ts-vpn":             true,
		"eth0":               false,
		"Wi-Fi":              false,
		"Loopback Pseudo-Interface 1": false,
	}
	for name, want := range cases {
		if got := isTailscaleInterface(name); got != want {
			t.Errorf("isTailscaleInterface(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestBestFew_PrefersTailscaleAndLAN(t *testing.T) {
	in := []shareCandidate{
		{Label: "Tailscale", URI: "ts1"},
		{Label: "Tailscale", URI: "ts2"},
		{Label: "LAN", URI: "lan1"},
		{Label: "LAN", URI: "lan2"},
		{Label: "Loopback", URI: "lo"},
	}
	got := bestFew(in)
	if len(got) != 2 {
		t.Fatalf("expected 2 (one Tailscale, one LAN), got %d: %v", len(got), got)
	}
	labels := []string{got[0].Label, got[1].Label}
	want := strings.Join([]string{"Tailscale", "LAN"}, ",")
	if strings.Join(labels, ",") != want {
		t.Errorf("got labels %v, want [Tailscale LAN]", labels)
	}
}

func TestBestFew_FallsBackToLoopback(t *testing.T) {
	in := []shareCandidate{{Label: "Loopback", URI: "lo"}}
	got := bestFew(in)
	if len(got) != 1 || got[0].Label != "Loopback" {
		t.Fatalf("expected single Loopback fallback, got %v", got)
	}
}
