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

func TestFileReadExecutor_BasicRead(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "test.txt")
	os.WriteFile(filePath, []byte("hello\nworld\n"), 0644)
	exec := &FileReadExecutor{}
	result, err := exec.Execute(context.Background(), map[string]interface{}{"path": filePath})
	if err != nil { t.Fatalf("error: %v", err) }
	if !result.Success { t.Fatalf("expected success, got: %s", result.Error) }
	if !strings.Contains(result.Output, "hello") { t.Error("expected hello") }
}

func TestFileReadExecutor_FilePathAlias(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "test.txt")
	os.WriteFile(filePath, []byte("content\n"), 0644)
	exec := &FileReadExecutor{}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{"file_path": filePath})
	if !result.Success { t.Errorf("alias should work: %s", result.Error) }
}

func TestFileReadExecutor_EmptyPath(t *testing.T) {	t.Parallel()

	exec := &FileReadExecutor{}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{})
	if result.Success { t.Error("expected failure") }
}

func TestFileWriteExecutor_BasicWrite(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "write.txt")
	exec := &FileWriteExecutor{}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{"path": filePath, "content": "written"})
	if !result.Success { t.Fatalf("expected success, got: %s", result.Error) }
	data, _ := os.ReadFile(filePath)
	if string(data) != "written" { t.Errorf("got %q", string(data)) }
}

func TestFileWriteExecutor_EmptyPath(t *testing.T) {	t.Parallel()

	exec := &FileWriteExecutor{}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{"content": "x"})
	if result.Success { t.Error("expected failure") }
}

func TestFileEditExecutor_BasicEdit(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "edit.txt")
	os.WriteFile(filePath, []byte("old text\n"), 0644)
	exec := &FileEditExecutor{}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{"path": filePath, "old_string": "old", "new_string": "new"})
	if !result.Success { t.Fatalf("expected success, got: %s", result.Error) }
	data, _ := os.ReadFile(filePath)
	if !strings.Contains(string(data), "new") { t.Error("expected new") }
}

func TestFileEditExecutor_EmptyPath(t *testing.T) {	t.Parallel()

	exec := &FileEditExecutor{}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{"old_string": "x", "new_string": "y"})
	if result.Success { t.Error("expected failure") }
}

func TestFileEditExecutor_ReplaceAll(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "edit.txt")
	os.WriteFile(filePath, []byte("aa bb aa cc aa\n"), 0644)
	exec := &FileEditExecutor{}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{"path": filePath, "old_string": "aa", "new_string": "zz", "replace_all": true})
	if !result.Success { t.Fatalf("expected success, got: %s", result.Error) }
	if result.MatchCount != 3 { t.Errorf("expected 3, got %d", result.MatchCount) }
}

func TestFileCountLines(t *testing.T) {	t.Parallel()

	if fileCountLines("") != 0 { t.Error("empty=0") }
	if fileCountLines("a\nb") != 2 { t.Error("two=2") }
}

func TestFileFormatLineNum(t *testing.T) {	t.Parallel()

	if got := fileFormatLineNum(1); got != "     1" { t.Errorf("got %q", got) }
}

func TestFileDiffContext(t *testing.T) {	t.Parallel()

	result := fileDiffContext("")
	if !strings.Contains(result, "empty") { t.Error("expected empty") }
}

func TestValidatePath(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "test.txt")
	os.WriteFile(filePath, []byte("x"), 0644)
	if err := ValidatePath(filePath); err != nil { t.Errorf("valid rejected: %v", err) }
}
