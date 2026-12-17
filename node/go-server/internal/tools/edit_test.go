// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEditExecutor_SuccessfulReplacement(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "edit.txt")
	os.WriteFile(filePath, []byte("hello world\nfoo bar\n"), 0644)
	exec := &EditExecutor{}
	params := map[string]interface{}{"file_path": filePath, "old_string": "hello", "new_string": "goodbye"}
	result, err := exec.Execute(context.Background(), params)
	if err != nil { t.Fatalf("error: %v", err) }
	if !result.Success { t.Fatalf("expected success, got: %s", result.Error) }
	if result.MatchCount != 1 { t.Errorf("expected 1, got %d", result.MatchCount) }
	data, _ := os.ReadFile(filePath)
	if !strings.Contains(string(data), "goodbye") { t.Error("expected goodbye") }
}

func TestEditExecutor_OldStringNotFound(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "edit.txt")
	os.WriteFile(filePath, []byte("hello world\n"), 0644)
	exec := &EditExecutor{}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{"file_path": filePath, "old_string": "nonexistent", "new_string": "x"})
	if result.Success { t.Error("expected failure") }
}

func TestEditExecutor_MultipleWithoutReplaceAll(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "edit.txt")
	os.WriteFile(filePath, []byte("foo bar foo baz foo\n"), 0644)
	exec := &EditExecutor{}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{"file_path": filePath, "old_string": "foo", "new_string": "qux"})
	if result.Success { t.Error("expected failure for multiple occurrences") }
}

func TestEditExecutor_ReplaceAll(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "edit.txt")
	os.WriteFile(filePath, []byte("foo bar foo baz foo\n"), 0644)
	exec := &EditExecutor{}
	params := map[string]interface{}{"file_path": filePath, "old_string": "foo", "new_string": "qux", "replace_all": true}
	result, _ := exec.Execute(context.Background(), params)
	if !result.Success { t.Fatalf("expected success, got: %s", result.Error) }
	if result.MatchCount != 3 { t.Errorf("expected 3, got %d", result.MatchCount) }
}

func TestEditExecutor_RegexReplacement(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "edit.txt")
	os.WriteFile(filePath, []byte("version = 1.2.3\n"), 0644)
	exec := &EditExecutor{}
	params := map[string]interface{}{"file_path": filePath, "old_string": "version = [0-9]+\\.[0-9]+\\.[0-9]+", "new_string": "version = 2.0.0", "use_regex": true}
	result, _ := exec.Execute(context.Background(), params)
	if !result.Success { t.Fatalf("expected success, got: %s", result.Error) }
	data, _ := os.ReadFile(filePath)
	if !strings.Contains(string(data), "version = 2.0.0") { t.Error("expected version = 2.0.0") }
}

func TestEditExecutor_InvalidRegex(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "edit.txt")
	os.WriteFile(filePath, []byte("content\n"), 0644)
	exec := &EditExecutor{}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{"file_path": filePath, "old_string": "[invalid", "new_string": "x", "use_regex": true})
	if result.Success { t.Error("expected failure") }
}

func TestEditExecutor_EmptyFilePath(t *testing.T) {	t.Parallel()

	exec := &EditExecutor{}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{"file_path": "", "old_string": "x", "new_string": "y"})
	if result.Success { t.Error("expected failure") }
}

func TestEditExecutor_EmptyOldString(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "edit.txt")
	os.WriteFile(filePath, []byte("content\n"), 0644)
	exec := &EditExecutor{}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{"file_path": filePath, "old_string": "", "new_string": "x"})
	if result.Success { t.Error("expected failure") }
}

func TestEditExecutor_Deletion(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "edit.txt")
	os.WriteFile(filePath, []byte("keep DELETE_ME rest\n"), 0644)
	exec := &EditExecutor{}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{"file_path": filePath, "old_string": "DELETE_ME ", "new_string": ""})
	if !result.Success { t.Fatalf("expected success, got: %s", result.Error) }
	data, _ := os.ReadFile(filePath)
	if string(data) != "keep rest\n" { t.Errorf("got: %q", string(data)) }
}

func TestEditExecutor_NonExistentFile(t *testing.T) {	t.Parallel()

	exec := &EditExecutor{}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{"file_path": filepath.Join(t.TempDir(), "nope.txt"), "old_string": "x", "new_string": "y"})
	if result.Success { t.Error("expected failure") }
}

func TestEditExecutor_DryRun(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "dryrun.txt")
	orig := "hello world\n"
	os.WriteFile(filePath, []byte(orig), 0644)
	exec := &EditExecutor{}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{"file_path": filePath, "old_string": "hello", "new_string": "goodbye", "dry_run": true})
	if !result.Success { t.Fatalf("expected success, got: %s", result.Error) }
	data, _ := os.ReadFile(filePath)
	if string(data) != orig { t.Error("file should not change in dry run") }
}

func TestEditExecutor_CreateBackup(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "backup.txt")
	os.WriteFile(filePath, []byte("original\n"), 0644)
	exec := &EditExecutor{}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{"file_path": filePath, "old_string": "original", "new_string": "modified", "create_backup": true})
	if !result.Success { t.Fatalf("expected success, got: %s", result.Error) }
	bdata, _ := os.ReadFile(filePath + ".bak")
	if !strings.Contains(string(bdata), "original") { t.Error("backup should have original") }
}

func TestEditExecutor_RestoreBackup(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "restore.txt")
	os.WriteFile(filePath, []byte("modified\n"), 0644)
	os.WriteFile(filePath+".bak", []byte("original\n"), 0644)
	exec := &EditExecutor{}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{"file_path": filePath, "restore_backup": true})
	if !result.Success { t.Fatalf("expected success, got: %s", result.Error) }
	data, _ := os.ReadFile(filePath)
	if !strings.Contains(string(data), "original") { t.Error("should be restored") }
}

func TestCountLines(t *testing.T) {	t.Parallel()

	if countLines("") != 0 { t.Error("empty=0") }
	if countLines("one") != 1 { t.Error("one=1") }
	if countLines("a\nb") != 2 { t.Error("two=2") }
}

func TestEditExecutor_GetDiffPreview(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "preview.txt")
	os.WriteFile(filePath, []byte("hello world\n"), 0644)
	exec := &EditExecutor{}
	old, newC, err := exec.GetDiffPreview(map[string]interface{}{"file_path": filePath, "old_string": "hello", "new_string": "goodbye"})
	if err != nil { t.Fatalf("error: %v", err) }
	if !strings.Contains(old, "hello") { t.Error("old should have hello") }
	if !strings.Contains(newC, "goodbye") { t.Error("new should have goodbye") }
}
