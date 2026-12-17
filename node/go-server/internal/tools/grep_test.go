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

func TestGrepExecutor_BasicSearch(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "search.txt")
	os.WriteFile(filePath, []byte("line one\nline two\nline three\n"), 0644)
	exec := &GrepExecutor{}
	params := map[string]interface{}{"pattern": "two", "path": filePath}
	result, err := exec.Execute(context.Background(), params)
	if err != nil { t.Fatalf("error: %v", err) }
	if !result.Success { t.Fatalf("expected success, got: %s", result.Error) }
	if result.MatchCount != 1 { t.Errorf("expected 1, got %d", result.MatchCount) }
}

func TestGrepExecutor_RegexSearch(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "regex.txt")
	os.WriteFile(filePath, []byte("func TestFoo(t)\nfunc TestBar(t)\nvar x = 1\n"), 0644)
	exec := &GrepExecutor{}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{"pattern": "func Test.*", "path": filePath})
	if !result.Success { t.Fatalf("expected success, got: %s", result.Error) }
	if result.MatchCount != 2 { t.Errorf("expected 2, got %d", result.MatchCount) }
}

func TestGrepExecutor_DirectorySearch(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	os.WriteFile(filepath.Join(tmpDir, "a.txt"), []byte("target line\n"), 0644)
	os.WriteFile(filepath.Join(tmpDir, "b.txt"), []byte("no match\n"), 0644)
	exec := &GrepExecutor{}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{"pattern": "target", "path": tmpDir})
	if !result.Success { t.Fatalf("expected success, got: %s", result.Error) }
	if result.MatchCount < 1 { t.Error("expected matches") }
}

func TestGrepExecutor_EmptyPattern(t *testing.T) {	t.Parallel()

	exec := &GrepExecutor{}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{"pattern": ""})
	if result.Success { t.Error("expected failure") }
}

func TestGrepExecutor_InvalidRegex(t *testing.T) {	t.Parallel()

	exec := &GrepExecutor{}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{"pattern": "[invalid", "path": t.TempDir()})
	if result.Success { t.Error("expected failure") }
}

func TestGrepExecutor_CaseInsensitive(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "case.txt")
	os.WriteFile(filePath, []byte("Hello World\nhello world\n"), 0644)
	exec := &GrepExecutor{}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{"pattern": "hello", "path": filePath, "case_insensitive": true})
	if !result.Success { t.Fatalf("expected success, got: %s", result.Error) }
	if result.MatchCount != 2 { t.Errorf("expected 2, got %d", result.MatchCount) }
}

func TestGrepExecutor_OutputModeFilesWithMatches(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	os.WriteFile(filepath.Join(tmpDir, "a.txt"), []byte("match\n"), 0644)
	exec := &GrepExecutor{}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{"pattern": "match", "path": tmpDir, "output_mode": "files_with_matches"})
	if !result.Success { t.Fatalf("expected success, got: %s", result.Error) }
	if !strings.Contains(result.Output, "a.txt") { t.Error("expected filename") }
}

func TestGrepExecutor_OutputModeCount(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	os.WriteFile(filepath.Join(tmpDir, "a.txt"), []byte("x\nx\nx\n"), 0644)
	exec := &GrepExecutor{}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{"pattern": "x", "path": tmpDir, "output_mode": "count"})
	if !result.Success { t.Fatalf("expected success, got: %s", result.Error) }
	if !strings.Contains(result.Output, "3") { t.Error("expected 3") }
}

func TestGrepExecutor_GlobFilter(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	os.WriteFile(filepath.Join(tmpDir, "match.go"), []byte("target\n"), 0644)
	os.WriteFile(filepath.Join(tmpDir, "skip.txt"), []byte("target\n"), 0644)
	exec := &GrepExecutor{}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{"pattern": "target", "path": tmpDir, "glob": "*.go"})
	if !result.Success { t.Fatalf("expected success, got: %s", result.Error) }
	if result.FilesMatched != 1 { t.Errorf("expected 1, got %d", result.FilesMatched) }
}

func TestGrepExecutor_NoMatches(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	os.WriteFile(filepath.Join(tmpDir, "a.txt"), []byte("hello\n"), 0644)
	exec := &GrepExecutor{}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{"pattern": "nonexistent", "path": tmpDir})
	if !result.Success { t.Fatalf("expected success, got: %s", result.Error) }
	if result.MatchCount != 0 { t.Errorf("expected 0, got %d", result.MatchCount) }
}

func TestIsBinaryFileByExtension(t *testing.T) {	t.Parallel()

	if !isBinaryFileByExtension("file.exe") { t.Error("exe=binary") }
	if !isBinaryFileByExtension("file.png") { t.Error("png=binary") }
	if isBinaryFileByExtension("file.go") { t.Error("go!=binary") }
	if isBinaryFileByExtension("file.txt") { t.Error("txt!=binary") }
}
