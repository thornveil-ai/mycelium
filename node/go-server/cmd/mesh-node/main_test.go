// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/jeranaias/mycelium/internal/architect"
)

func TestAnnotateListenError_PortInUseLinux(t *testing.T) {
	in := errors.New("listen tcp :8092: bind: address already in use")
	out := annotateListenError(in, 8092)
	if !strings.Contains(out.Error(), "8092 is already in use") {
		t.Fatalf("expected port-in-use hint, got: %v", out)
	}
	if !strings.Contains(out.Error(), "--port") {
		t.Fatalf("expected --port hint, got: %v", out)
	}
	if !errors.Is(out, in) {
		t.Fatal("annotated error must wrap the original")
	}
}

func TestAnnotateListenError_PortInUseWindows(t *testing.T) {
	in := errors.New("listen tcp :8092: bind: Only one usage of each socket address (protocol/network address/port) is normally permitted.")
	out := annotateListenError(in, 8092)
	if !strings.Contains(out.Error(), "is already in use") {
		t.Fatalf("expected port-in-use hint on Windows error, got: %v", out)
	}
}

func TestAnnotateListenError_PassesThroughOtherErrors(t *testing.T) {
	in := errors.New("listen tcp :8092: some other error")
	out := annotateListenError(in, 8092)
	if out.Error() != in.Error() {
		t.Fatalf("non-port error should pass through unchanged, got: %v", out)
	}
}

func TestParseTier_KnownValues(t *testing.T) {
	cases := map[string]architect.HardwareTier{
		"micro":    architect.TierMicro,
		"edge":     architect.TierEdge,
		"standard": architect.TierStandard,
		"power":    architect.TierPower,
		"fortress": architect.TierFortress,
	}
	for s, want := range cases {
		if got := parseTier(s); got != want {
			t.Errorf("parseTier(%q) = %s, want %s", s, got, want)
		}
	}
}

func TestParseTier_UnknownDefaultsToMicro(t *testing.T) {
	if got := parseTier("garbage"); got != architect.TierMicro {
		t.Errorf("parseTier(unknown) = %s, want micro", got)
	}
}

func TestChooseNodeID_GeneratesWhenEmpty(t *testing.T) {
	id := chooseNodeID("")
	if !strings.HasPrefix(id, "node-") {
		t.Fatalf("generated ID lacks prefix: %s", id)
	}
}

func TestChooseNodeID_PreservesExplicit(t *testing.T) {
	if got := chooseNodeID("node-custom"); got != "node-custom" {
		t.Errorf("explicit ID lost: got %s", got)
	}
}

func TestChooseDisplayName_DefaultsToHostname(t *testing.T) {
	name := chooseDisplayName("")
	if name == "" {
		t.Fatal("display name fell back to empty (should be hostname or fallback)")
	}
}
