// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package tools

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGetToolDiffPreview_Edit(t *testing.T) {
	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "diff.txt")
	os.WriteFile(filePath, []byte("hello world\n"), 0644)
	preview, err := GetToolDiffPreview("Edit", map[string]interface{}{"file_path": filePath, "old_string": "hello", "new_string": "goodbye"})
	if err != nil { t.Fatalf("error: %v", err) }
	if preview == nil { t.Fatal("expected preview") }
	if preview.ToolName != "Edit" { t.Errorf("got %s", preview.ToolName) }
}

func TestGetToolDiffPreview_Write(t *testing.T) {
	tmpDir := t.TempDir()
	preview, err := GetToolDiffPreview("Write", map[string]interface{}{"file_path": filepath.Join(tmpDir, "new.txt"), "content": "new"})
	if err != nil { t.Fatalf("error: %v", err) }
	if preview == nil { t.Fatal("expected preview") }
}

func TestGetToolDiffPreview_Unsupported(t *testing.T) {
	preview, err := GetToolDiffPreview("Bash", map[string]interface{}{})
	if err != nil { t.Fatalf("error: %v", err) }
	if preview != nil { t.Error("expected nil") }
}

func TestShouldShowDiff(t *testing.T) {
	if !ShouldShowDiff("Edit", map[string]interface{}{}) { t.Error("Edit should show") }
	if !ShouldShowDiff("Write", map[string]interface{}{}) { t.Error("Write should show") }
	if ShouldShowDiff("Bash", map[string]interface{}{}) { t.Error("Bash should not") }
	if ShouldShowDiff("Edit", map[string]interface{}{"restore_backup": true}) { t.Error("restore should not") }
}

func TestDiffHistory(t *testing.T) {
	h := NewDiffHistory()
	if h.Count() != 0 { t.Error("expected 0") }
	h.Add(DiffHistoryEntry{ToolName: "Edit", FilePath: "/test.txt", MessageID: "m1"})
	h.Add(DiffHistoryEntry{ToolName: "Write", FilePath: "/other.txt", MessageID: "m2"})
	if h.Count() != 2 { t.Errorf("got %d", h.Count()) }
	if len(h.GetByMessageID("m1")) != 1 { t.Error("expected 1") }
	if len(h.GetByFile("/test.txt")) != 1 { t.Error("expected 1") }
}
