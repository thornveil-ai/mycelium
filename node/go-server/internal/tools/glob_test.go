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

func TestGlobExecutor_BasicPattern(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	os.WriteFile(filepath.Join(tmpDir, "file1.go"), []byte("package main"), 0644)
	os.WriteFile(filepath.Join(tmpDir, "file2.go"), []byte("package main"), 0644)
	os.WriteFile(filepath.Join(tmpDir, "file3.txt"), []byte("text"), 0644)
	exec := &GlobExecutor{}
	params := map[string]interface{}{"pattern": "*.go", "path": tmpDir}
	result, err := exec.Execute(context.Background(), params)
	if err != nil { t.Fatalf("error: %v", err) }
	if !result.Success { t.Fatalf("expected success, got: %s", result.Error) }
	if result.FilesMatched != 2 { t.Errorf("expected 2, got %d", result.FilesMatched) }
}

func TestGlobExecutor_RecursivePattern(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	subDir := filepath.Join(tmpDir, "sub")
	os.Mkdir(subDir, 0755)
	os.WriteFile(filepath.Join(tmpDir, "root.go"), []byte("x"), 0644)
	os.WriteFile(filepath.Join(subDir, "nested.go"), []byte("x"), 0644)
	exec := &GlobExecutor{}
	params := map[string]interface{}{"pattern": "**/*.go", "path": tmpDir}
	result, _ := exec.Execute(context.Background(), params)
	if !result.Success { t.Fatalf("expected success, got: %s", result.Error) }
	if result.FilesMatched < 2 { t.Errorf("expected >=2, got %d", result.FilesMatched) }
}

func TestGlobExecutor_EmptyResults(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	exec := &GlobExecutor{}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{"pattern": "*.xyz", "path": tmpDir})
	if !result.Success { t.Fatalf("expected success, got: %s", result.Error) }
	if result.FilesMatched != 0 { t.Errorf("expected 0, got %d", result.FilesMatched) }
}

func TestGlobExecutor_EmptyPattern(t *testing.T) {	t.Parallel()

	exec := &GlobExecutor{}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{"pattern": ""})
	if result.Success { t.Error("expected failure") }
}

func TestGlobExecutor_PathTraversalPattern(t *testing.T) {	t.Parallel()

	exec := &GlobExecutor{}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{"pattern": "../../../etc/*.conf"})
	if result.Success { t.Error("expected failure for path traversal") }
}

func TestGlobExecutor_IgnoresGitDir(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	gitDir := filepath.Join(tmpDir, ".git")
	os.Mkdir(gitDir, 0755)
	os.WriteFile(filepath.Join(gitDir, "config"), []byte("x"), 0644)
	os.WriteFile(filepath.Join(tmpDir, "main.go"), []byte("x"), 0644)
	exec := &GlobExecutor{}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{"pattern": "**/*", "path": tmpDir})
	if !result.Success { t.Fatalf("expected success, got: %s", result.Error) }
	if strings.Contains(result.Output, ".git") { t.Error("should not include .git") }
}

func TestGlobExecutor_MaxResults(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	for i := 0; i < 10; i++ {
		os.WriteFile(filepath.Join(tmpDir, "file"+strings.Repeat("x", i)+".txt"), []byte("x"), 0644)
	}
	exec := &GlobExecutor{MaxResults: 3}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{"pattern": "*.txt", "path": tmpDir})
	if !result.Success { t.Fatalf("expected success, got: %s", result.Error) }
	if !result.Truncated { t.Error("expected truncated") }
}

func TestValidateGlobPattern(t *testing.T) {	t.Parallel()

	if err := validateGlobPattern("*.go"); err != nil { t.Errorf("valid rejected: %v", err) }
	if err := validateGlobPattern("../*.go"); err == nil { t.Error("traversal should be rejected") }
}

func TestMatchGlobPattern(t *testing.T) {	t.Parallel()

	got, err := matchGlobPattern("*.go", "main.go")
	if err != nil { t.Fatal(err) }
	if !got { t.Error("expected match") }
	got, _ = matchGlobPattern("*.go", "main.txt")
	if got { t.Error("expected no match") }
}

func TestExtractBasePathFromPattern(t *testing.T) {	t.Parallel()

	p, b := extractBasePathFromPattern("**/*.go", ".")
	if p != "**/*.go" || b != "." { t.Errorf("p=%q, b=%q", p, b) }
}

func TestPatternError(t *testing.T) {	t.Parallel()

	e := &PatternError{Pattern: "p", Reason: "r"}
	if !strings.Contains(e.Error(), "p") || !strings.Contains(e.Error(), "r") { t.Error("bad error") }
}
