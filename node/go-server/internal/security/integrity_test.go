// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package security

import (
	"os"
	"path/filepath"
	"testing"
)

// Item 28e: integrity_test.go - SI-7 Integrity Verification Tests

func TestNewIntegrityManagerUnsigned(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	checksumFile := filepath.Join(tmpDir, "checksums.json")
	im, err := NewIntegrityManagerUnsigned(checksumFile)
	if err != nil {
		t.Fatalf("NewIntegrityManagerUnsigned failed: %v", err)
	}
	if im == nil {
		t.Fatal("NewIntegrityManagerUnsigned returned nil")
	}
}

func TestComputeChecksum_ValidFile(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "test.txt")
	if err := os.WriteFile(testFile, []byte("hello world"), 0600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	checksumFile := filepath.Join(tmpDir, "checksums.json")
	im, _ := NewIntegrityManagerUnsigned(checksumFile)
	checksum, err := im.ComputeChecksum(testFile)
	if err != nil {
		t.Fatalf("ComputeChecksum failed: %v", err)
	}
	if checksum == "" {
		t.Error("checksum should not be empty")
	}
	if len(checksum) != 64 {
		t.Errorf("expected 64 hex chars for SHA-256, got %d", len(checksum))
	}
}

func TestComputeChecksum_Deterministic(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "test.txt")
	if err := os.WriteFile(testFile, []byte("deterministic content"), 0600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	checksumFile := filepath.Join(tmpDir, "checksums.json")
	im, _ := NewIntegrityManagerUnsigned(checksumFile)
	cs1, _ := im.ComputeChecksum(testFile)
	cs2, _ := im.ComputeChecksum(testFile)
	if cs1 != cs2 {
		t.Errorf("checksum not deterministic: %s != %s", cs1, cs2)
	}
}

func TestComputeChecksum_NonexistentFile(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	checksumFile := filepath.Join(tmpDir, "checksums.json")
	im, _ := NewIntegrityManagerUnsigned(checksumFile)
	_, err := im.ComputeChecksum(filepath.Join(tmpDir, "nonexistent.txt"))
	if err == nil {
		t.Error("expected error for nonexistent file")
	}
}

func TestAddFile_AndVerify(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "test.txt")
	if err := os.WriteFile(testFile, []byte("integrity test data"), 0600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	checksumFile := filepath.Join(tmpDir, "checksums.json")
	im, _ := NewIntegrityManagerUnsigned(checksumFile)
	err := im.AddFile(testFile)
	if err != nil {
		t.Fatalf("AddFile failed: %v", err)
	}
	valid, err := im.VerifyFile(testFile)
	if err != nil {
		t.Fatalf("VerifyFile failed: %v", err)
	}
	if !valid {
		t.Error("file should be valid after AddFile")
	}
}

func TestVerifyFile_ModifiedFile(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "test.txt")
	if err := os.WriteFile(testFile, []byte("original content"), 0600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	checksumFile := filepath.Join(tmpDir, "checksums.json")
	im, _ := NewIntegrityManagerUnsigned(checksumFile)
	_ = im.AddFile(testFile)

	if err := os.WriteFile(testFile, []byte("modified content"), 0600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	valid, err := im.VerifyFile(testFile)
	if err != nil {
		t.Fatalf("VerifyFile failed: %v", err)
	}
	if valid {
		t.Error("modified file should fail verification")
	}
}

func TestRemoveFile(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "test.txt")
	if err := os.WriteFile(testFile, []byte("remove test"), 0600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	checksumFile := filepath.Join(tmpDir, "checksums.json")
	im, _ := NewIntegrityManagerUnsigned(checksumFile)
	_ = im.AddFile(testFile)
	err := im.RemoveFile(testFile)
	if err != nil {
		t.Fatalf("RemoveFile failed: %v", err)
	}
}

func TestGetBaseline(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	checksumFile := filepath.Join(tmpDir, "checksums.json")
	im, _ := NewIntegrityManagerUnsigned(checksumFile)
	baseline := im.GetBaseline()
	_ = baseline
}

func TestGetChecksumFile(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	checksumFile := filepath.Join(tmpDir, "checksums.json")
	im, _ := NewIntegrityManagerUnsigned(checksumFile)
	result := im.GetChecksumFile()
	if result != checksumFile {
		t.Errorf("expected checksum file %s, got %s", checksumFile, result)
	}
}

func TestSave_AndReload(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "test.txt")
	if err := os.WriteFile(testFile, []byte("save test data"), 0600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	checksumFile := filepath.Join(tmpDir, "checksums.json")
	im, _ := NewIntegrityManagerUnsigned(checksumFile)
	_ = im.AddFile(testFile)
	err := im.Save()
	if err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	if _, err := os.Stat(checksumFile); os.IsNotExist(err) {
		t.Error("checksum file should exist after Save")
	}
}

func TestVerifyAll(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	file1 := filepath.Join(tmpDir, "file1.txt")
	file2 := filepath.Join(tmpDir, "file2.txt")
	if err := os.WriteFile(file1, []byte("file one"), 0600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	if err := os.WriteFile(file2, []byte("file two"), 0600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	checksumFile := filepath.Join(tmpDir, "checksums.json")
	im, _ := NewIntegrityManagerUnsigned(checksumFile)
	_ = im.AddFile(file1)
	_ = im.AddFile(file2)

	results, err := im.VerifyAll()
	if err != nil {
		t.Fatalf("VerifyAll failed: %v", err)
	}
	for _, r := range results {
		if !r.Valid {
			t.Errorf("file %s should be valid", r.Path)
		}
	}
}

func TestChecksumAlgorithm_IsSHA256(t *testing.T) {	t.Parallel()

	if ChecksumAlgorithm != "SHA-256" {
		t.Errorf("expected ChecksumAlgorithm SHA-256, got %s", ChecksumAlgorithm)
	}
}

func TestAddFile_ReAdd_UpdatesChecksum(t *testing.T) {	t.Parallel()

	tmpDir := t.TempDir()
	testFile := filepath.Join(tmpDir, "test.txt")
	if err := os.WriteFile(testFile, []byte("original"), 0600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	checksumFile := filepath.Join(tmpDir, "checksums.json")
	im, _ := NewIntegrityManagerUnsigned(checksumFile)
	_ = im.AddFile(testFile)

	// Modify and re-add
	if err := os.WriteFile(testFile, []byte("updated content"), 0600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	err := im.AddFile(testFile)
	if err != nil {
		t.Fatalf("AddFile (re-add) failed: %v", err)
	}

	// Should now verify with updated content
	valid, err := im.VerifyFile(testFile)
	if err != nil {
		t.Fatalf("VerifyFile failed: %v", err)
	}
	if !valid {
		t.Error("file should be valid after re-add with updated content")
	}
}
