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

func TestWriteExecutor_WriteNewFile(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "new.txt")
	exec := &WriteExecutor{}
	params := map[string]interface{}{"file_path": filePath, "content": "hello world\n"}
	result, err := exec.Execute(context.Background(), params)
	if err != nil { t.Fatalf("unexpected error: %v", err) }
	if !result.Success { t.Fatalf("expected success, got: %s", result.Error) }
	data, _ := os.ReadFile(filePath)
	if string(data) != "hello world\n" { t.Errorf("content mismatch: %q", string(data)) }
}

func TestWriteExecutor_OverwriteExisting(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "existing.txt")
	os.WriteFile(filePath, []byte("old"), 0644)
	exec := &WriteExecutor{}
	params := map[string]interface{}{"file_path": filePath, "content": "new"}
	result, _ := exec.Execute(context.Background(), params)
	if !result.Success { t.Fatalf("expected success, got: %s", result.Error) }
	data, _ := os.ReadFile(filePath)
	if string(data) != "new" { t.Errorf("expected new, got %q", string(data)) }
}

func TestWriteExecutor_EmptyFilePath(t *testing.T) {	t.Parallel()

	exec := &WriteExecutor{}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{"file_path": "", "content": "x"})
	if result.Success { t.Error("expected failure") }
}

func TestWriteExecutor_ContentTooLarge(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	exec := &WriteExecutor{MaxFileSize: 100}
	params := map[string]interface{}{"file_path": filepath.Join(tmpDir, "large.txt"), "content": strings.Repeat("x", 200)}
	result, _ := exec.Execute(context.Background(), params)
	if result.Success { t.Error("expected failure") }
}

func TestWriteExecutor_CreatesDirs(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "sub", "dir", "file.txt")
	exec := &WriteExecutor{}
	params := map[string]interface{}{"file_path": filePath, "content": "nested"}
	result, _ := exec.Execute(context.Background(), params)
	if !result.Success { t.Fatalf("expected success, got: %s", result.Error) }
	data, _ := os.ReadFile(filePath)
	if string(data) != "nested" { t.Errorf("got %q", string(data)) }
}

func TestWriteExecutor_SensitiveFile(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	names := []string{".env", "id_rsa", "credentials.json"}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {			t.Parallel()

			exec := &WriteExecutor{}
			params := map[string]interface{}{"file_path": filepath.Join(tmpDir, name), "content": "secret"}
			result, _ := exec.Execute(context.Background(), params)
			if result.Success { t.Errorf("expected failure for %s", name) }
		})
	}
}

func TestWriteExecutor_SensitiveExtensions(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	for _, name := range []string{"cert.pem", "server.key", "auth.p12"} {
		t.Run(name, func(t *testing.T) {			t.Parallel()

			exec := &WriteExecutor{}
			result, _ := exec.Execute(context.Background(), map[string]interface{}{"file_path": filepath.Join(tmpDir, name), "content": "x"})
			if result.Success { t.Errorf("expected failure for %s", name) }
		})
	}
}

func TestWriteExecutor_WriteToDirectory(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	dirPath := filepath.Join(tmpDir, "mydir")
	os.Mkdir(dirPath, 0755)
	exec := &WriteExecutor{}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{"file_path": dirPath, "content": "x"})
	if result.Success { t.Error("expected failure writing to dir") }
}

func TestWriteExecutor_ContextCancellation(t *testing.T) {	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	exec := &WriteExecutor{}
	result, _ := exec.Execute(ctx, map[string]interface{}{"file_path": filepath.Join(t.TempDir(), "x.txt"), "content": "x"})
	if result.Success { t.Error("expected failure") }
}

func TestWriteExecutor_BackupOriginal(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "backup.txt")
	os.WriteFile(filePath, []byte("original"), 0644)
	exec := &WriteExecutor{BackupOriginal: true}
	params := map[string]interface{}{"file_path": filePath, "content": "replacement"}
	result, _ := exec.Execute(context.Background(), params)
	if !result.Success { t.Fatalf("expected success, got: %s", result.Error) }
	data, err := os.ReadFile(filePath + ".bak")
	if err != nil { t.Fatalf("backup not found: %v", err) }
	if string(data) != "original" { t.Errorf("backup mismatch: %q", string(data)) }
}

func TestWriteExecutor_EmptyContent(t *testing.T) {	t.Parallel()

	exec := &WriteExecutor{}
	result, _ := exec.Execute(context.Background(), map[string]interface{}{"file_path": filepath.Join(t.TempDir(), "empty.txt"), "content": ""})
	if !result.Success { t.Fatalf("expected success, got: %s", result.Error) }
}

func TestWriteExecutor_GetDiffPreview(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	filePath := filepath.Join(tmpDir, "existing.txt")
	os.WriteFile(filePath, []byte("old"), 0644)
	exec := &WriteExecutor{}
	old, newC, err := exec.GetDiffPreview(map[string]interface{}{"file_path": filePath, "content": "new"})
	if err != nil { t.Fatalf("error: %v", err) }
	if old != "old" { t.Errorf("expected old, got: %q", old) }
	if newC != "new" { t.Errorf("expected new, got: %q", newC) }
}
