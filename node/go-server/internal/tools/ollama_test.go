// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package tools

import "testing"

func TestToolSupportLevel_String(t *testing.T) {	t.Parallel()

	if ToolSupportNone.String() != "None" { t.Error("None") }
	if ToolSupportBasic.String() != "Basic" { t.Error("Basic") }
	if ToolSupportGood.String() != "Good" { t.Error("Good") }
	if ToolSupportExcellent.String() != "Excellent" { t.Error("Excellent") }
}

func TestSupportsTools(t *testing.T) {	t.Parallel()

	if !SupportsTools("qwen2.5") { t.Error("qwen2.5 should support") }
	if !SupportsTools("llama3.1") { t.Error("llama3.1 should support") }
}

func TestGetToolSupportLevel(t *testing.T) {	t.Parallel()

	level := GetToolSupportLevel("qwen2.5")
	if level == ToolSupportNone { t.Error("expected support") }
}

func TestToolToOllama(t *testing.T) {	t.Parallel()

	r := NewRegistry()
	tool := r.Get("Read")
	if tool == nil { t.Fatal("Read not found") }
	ot := ToolToOllama(tool)
	if ot.Function.Name != "Read" { t.Error("expected Read") }
}

func TestRegistryToOllamaTools(t *testing.T) {	t.Parallel()

	r := NewRegistry()
	tools := r.ToOllamaTools()
	if len(tools) == 0 { t.Error("expected tools") }
}

func TestParseModelSize(t *testing.T) {	t.Parallel()

	if ParseModelSize("qwen2.5:7b") != 7.0 { t.Error("expected 7") }
	if ParseModelSize("llama3.1:70b") != 70.0 { t.Error("expected 70") }
}

func TestGetModelFamily(t *testing.T) {	t.Parallel()

	if GetModelFamily("qwen2.5:7b") != "qwen2.5" { t.Error("expected qwen2.5") }
}

func TestGetSizeTier(t *testing.T) {	t.Parallel()

	if GetSizeTier(1.0) != SizeTiny { t.Error("1B=Tiny") }
	if GetSizeTier(7.0) != SizeMedium { t.Error("7B=Medium") }
	if GetSizeTier(70.0) != SizeXLarge { t.Error("70B=XLarge") }
}

func TestGenerateToolSystemPrompt(t *testing.T) {	t.Parallel()

	r := NewRegistry()
	if GenerateToolSystemPrompt(r) == "" { t.Error("expected prompt") }
}

func TestToolCallingTips(t *testing.T) {	t.Parallel()

	if len(ToolCallingTips()) == 0 { t.Error("expected tips") }
}

func TestCheckAgenticCapability(t *testing.T) {	t.Parallel()

	rec := CheckAgenticCapability("qwen3:8b")
	if rec.Recommendation == "" && !rec.Suitable { t.Error("expected suitable or recommendation") }
}
