// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package tools

import (
	"testing"
)

func TestRiskLevel_String(t *testing.T) {	t.Parallel()

	if RiskLow.String() != "Low" { t.Error("Low") }
	if RiskMedium.String() != "Medium" { t.Error("Medium") }
	if RiskHigh.String() != "High" { t.Error("High") }
	if RiskCritical.String() != "Critical" { t.Error("Critical") }
	if RiskLevel(99).String() != "Unknown" { t.Error("Unknown") }
}

func TestRiskLevel_Color(t *testing.T) {	t.Parallel()

	if RiskLow.Color() == "" { t.Error("expected color") }
	if RiskCritical.Color() == "" { t.Error("expected color") }
}

func TestPermissionLevel_String(t *testing.T) {	t.Parallel()

	if PermissionAuto.String() != "Auto" { t.Error("Auto") }
	if PermissionAsk.String() != "Ask" { t.Error("Ask") }
	if PermissionNever.String() != "Never" { t.Error("Never") }
}

func TestTool_GetShortDescription(t *testing.T) {	t.Parallel()

	t.Run("with short", func(t *testing.T) {		t.Parallel()

		tool := &Tool{ShortDescription: "short", Description: "long"}
		if got := tool.GetShortDescription(); got != "short" { t.Errorf("got %q", got) }
	})
	t.Run("fallback", func(t *testing.T) {		t.Parallel()

		tool := &Tool{Description: "first\nsecond"}
		if got := tool.GetShortDescription(); got != "first" { t.Errorf("got %q", got) }
	})
	t.Run("single", func(t *testing.T) {		t.Parallel()

		tool := &Tool{Description: "only"}
		if got := tool.GetShortDescription(); got != "only" { t.Errorf("got %q", got) }
	})
}

func TestRegistry_RegisterAndGet(t *testing.T) {	t.Parallel()

	r := NewRegistry()
	if r.Get("Read") == nil { t.Error("Read should be registered") }
}

func TestRegistry_All(t *testing.T) {	t.Parallel()

	r := NewRegistry()
	if len(r.All()) == 0 { t.Error("expected tools") }
}

func TestRegistry_Permissions(t *testing.T) {	t.Parallel()

	r := NewRegistry()
	if r.GetPermission("Read") != PermissionAuto { t.Error("Read=Auto") }
	r.SetPermissionOverride("Read", PermissionAsk)
	if r.GetPermission("Read") != PermissionAsk { t.Error("override=Ask") }
	r.SetAlwaysAllow("Read", true)
	if r.GetPermission("Read") != PermissionAuto { t.Error("alwaysAllow=Auto") }
	if !r.IsAlwaysAllowed("Read") { t.Error("should be always allowed") }
}

func TestRegistry_NeedsPermission(t *testing.T) {	t.Parallel()

	r := NewRegistry()
	if r.NeedsPermission("Read") { t.Error("Read should not need permission") }
	if !r.NeedsPermission("Write") { t.Error("Write should need permission") }
}

func TestToolCall_Getters(t *testing.T) {	t.Parallel()

	tc := ToolCall{Name: "Test", Params: map[string]interface{}{"str": "hello", "num": float64(42), "flag": true}}
	if tc.GetString("str", "") != "hello" { t.Error("str") }
	if tc.GetString("missing", "def") != "def" { t.Error("missing") }
	if tc.GetInt("num", 0) != 42 { t.Error("num") }
	if tc.GetBool("flag", false) != true { t.Error("flag") }
}

func TestBuiltinToolsRegistered(t *testing.T) {	t.Parallel()

	r := NewRegistry()
	for _, name := range []string{"Read", "Write", "Edit", "Glob", "Grep", "Bash", "WebFetch", "WebSearch"} {
		if r.Get(name) == nil { t.Errorf("%s not registered", name) }
	}
}
