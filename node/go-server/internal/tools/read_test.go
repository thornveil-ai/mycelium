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

func TestReadExecutor_ReadExistingFile(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "test.txt")
	content := "line1\nline2\nline3\n"
	if err := os.WriteFile(filePath, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	exec := &ReadExecutor{}
	params := map[string]interface{}{"file_path": filePath}
	result, err := exec.Execute(context.Background(), params)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !result.Success {
		t.Fatalf("expected success, got error: %s", result.Error)
	}
	if !strings.Contains(result.Output, "line1") {
		t.Errorf("output should contain line1")
	}
}

func TestReadExecutor_NonExistentFile(t *testing.T) {	t.Parallel()

	exec := &ReadExecutor{}
	params := map[string]interface{}{"file_path": filepath.Join(t.TempDir(), "nonexistent.txt")}
	result, _ := exec.Execute(context.Background(), params)
	if result.Success {
		t.Error("expected failure for non-existent file")
	}
}

func TestReadExecutor_EmptyFilePath(t *testing.T) {	t.Parallel()

	exec := &ReadExecutor{}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{"file_path": ""})
	if result.Success {
		t.Error("expected failure for empty file_path")
	}
}

func TestReadExecutor_MissingFilePath(t *testing.T) {	t.Parallel()

	exec := &ReadExecutor{}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{})
	if result.Success {
		t.Error("expected failure")
	}
}

func TestReadExecutor_ReadDirectory(t *testing.T) {	t.Parallel()

	exec := &ReadExecutor{}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{"file_path": t.TempDir()})
	if result.Success {
		t.Error("expected failure for directory")
	}
}

func TestReadExecutor_OffsetAndLimit(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "lines.txt")
	var b strings.Builder
	for i := 1; i <= 20; i++ {
		b.WriteString("line-content\n")
	}
	os.WriteFile(filePath, []byte(b.String()), 0644)
	exec := &ReadExecutor{}
	params := map[string]interface{}{"file_path": filePath, "offset": float64(5), "limit": float64(3)}
	result, _ := exec.Execute(context.Background(), params)
	if !result.Success {
		t.Fatalf("expected success, got: %s", result.Error)
	}
	if result.LinesCount != 3 {
		t.Errorf("expected 3 lines, got %d", result.LinesCount)
	}
}

func TestReadExecutor_FileTooLarge(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "large.txt")
	os.WriteFile(filePath, make([]byte, 2000), 0644)
	exec := &ReadExecutor{MaxFileSize: 1000}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{"file_path": filePath})
	if result.Success {
		t.Error("expected failure for large file")
	}
}

func TestReadExecutor_BinaryFile(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "binary.bin")
	data := make([]byte, 100)
	data[10] = 0
	os.WriteFile(filePath, data, 0644)
	exec := &ReadExecutor{}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{"file_path": filePath})
	if result.Success {
		t.Error("expected failure for binary")
	}
}

func TestReadExecutor_SensitiveFile(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, ".env")
	os.WriteFile(filePath, []byte("SECRET=value"), 0644)
	exec := &ReadExecutor{}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{"file_path": filePath})
	if result.Success {
		t.Error("expected failure for sensitive file")
	}
}

func TestReadExecutor_AllowSensitiveOverride(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, ".env")
	os.WriteFile(filePath, []byte("SECRET=value\n"), 0644)
	exec := &ReadExecutor{AllowSensitiveFiles: true}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{"file_path": filePath})
	if !result.Success {
		t.Errorf("expected success with AllowSensitiveFiles, got: %s", result.Error)
	}
}

func TestReadExecutor_ContextCancellation(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "test.txt")
	os.WriteFile(filePath, []byte("content\n"), 0644)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	exec := &ReadExecutor{}
	result, _ := exec.Execute(ctx, map[string]interface{}{"file_path": filePath})
	if result.Success {
		t.Error("expected failure due to cancelled context")
	}
}

func TestGetIntParam(t *testing.T) {	t.Parallel()

	if got := getIntParam(map[string]interface{}{"x": 42}, "x", 0); got != 42 {
		t.Errorf("got %d", got)
	}
	if got := getIntParam(map[string]interface{}{"x": float64(42)}, "x", 0); got != 42 {
		t.Errorf("got %d", got)
	}
	if got := getIntParam(map[string]interface{}{}, "x", 99); got != 99 {
		t.Errorf("got %d", got)
	}
}

func TestFormatLineNumber(t *testing.T) {	t.Parallel()

	if got := formatLineNumber(1); got != "     1" {
		t.Errorf("got %q", got)
	}
}

func TestFormatSize(t *testing.T) {	t.Parallel()

	if got := formatSize(500); got != "500B" { t.Errorf("got %q", got) }
	if got := formatSize(1024); got != "1KB" { t.Errorf("got %q", got) }
	if got := formatSize(1048576); got != "1MB" { t.Errorf("got %q", got) }
}

func TestGetStringParam(t *testing.T) {	t.Parallel()

	p := map[string]interface{}{"key": "value"}
	if got := getStringParam(p, "key", "def"); got != "value" { t.Errorf("got %q", got) }
	if got := getStringParam(p, "missing", "def"); got != "def" { t.Errorf("got %q", got) }
}

func TestGetBoolParam(t *testing.T) {	t.Parallel()

	p := map[string]interface{}{"flag": true}
	if !getBoolParam(p, "flag", false) { t.Error("expected true") }
	if getBoolParam(p, "missing", false) { t.Error("expected false") }
}

func TestIsBinaryFileFromHandle(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	t.Run("text", func(t *testing.T) {		t.Parallel()

		path := filepath.Join(tmpDir, "text.txt")
		os.WriteFile(path, []byte("Hello World\n"), 0644)
		f, _ := os.Open(path)
		defer f.Close()
		if isBinaryFileFromHandle(f) { t.Error("text should not be binary") }
	})
	t.Run("binary", func(t *testing.T) {		t.Parallel()

		path := filepath.Join(tmpDir, "bin.dat")
		d := make([]byte, 100)
		d[50] = 0
		os.WriteFile(path, d, 0644)
		f, _ := os.Open(path)
		defer f.Close()
		if !isBinaryFileFromHandle(f) { t.Error("null bytes should be binary") }
	})
}

func TestReadSecurityError(t *testing.T) {	t.Parallel()

	e := &ReadSecurityError{Type: "t", Path: "/p", Message: "msg"}
	if e.Error() != "msg" { t.Errorf("got %q", e.Error()) }
}
