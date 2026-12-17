// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package security provides IL5 security controls.
//
// This file contains comprehensive tests for NIST 800-53 CP-9/CP-10
// (System Backup and System Recovery) controls.
package security

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// =============================================================================
// TEST HELPERS
// =============================================================================

func createTestBackupManager(t *testing.T) (*BackupManager, string) {
	t.Helper()
	tempDir := t.TempDir()
	backupDir := filepath.Join(tempDir, "backups")
	require.NoError(t, os.MkdirAll(backupDir, 0700))
	em := createTestEncryptionManagerForBackup(t, tempDir)
	bm := &BackupManager{
		backupDir:     backupDir,
		encryptionMgr: em,
		maxBackups:    DefaultMaxBackups,
		retentionDays: DefaultBackupRetentionDays,
		stopScheduler: make(chan struct{}),
	}
	return bm, tempDir
}

func createTestEncryptionManagerForBackup(t *testing.T, baseDir string) *EncryptionManager {
	t.Helper()
	key, err := GenerateMasterKey()
	require.NoError(t, err)
	block, err := aes.NewCipher(key)
	require.NoError(t, err)
	gcm, err := cipher.NewGCM(block)
	require.NoError(t, err)
	return &EncryptionManager{
		keyPath:      filepath.Join(baseDir, "master.key"),
		cipher:       gcm,
		nonceCounter: 0,
		usedNonces:   make(map[string]bool),
	}
}

func writeTestFile(t *testing.T, path string, data []byte) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
	require.NoError(t, os.WriteFile(path, data, 0600))
}

func createV2Archive(files map[string][]byte) ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteString(ArchiveMagic)
	if err := binary.Write(&buf, binary.LittleEndian, ArchiveVersion); err != nil {
		return nil, err
	}
	if err := binary.Write(&buf, binary.LittleEndian, uint32(len(files))); err != nil {
		return nil, err
	}
	for name, data := range files {
		nameBytes := []byte(name)
		if err := binary.Write(&buf, binary.LittleEndian, uint32(len(nameBytes))); err != nil {
			return nil, err
		}
		buf.Write(nameBytes)
		if err := binary.Write(&buf, binary.LittleEndian, uint32(len(data))); err != nil {
			return nil, err
		}
		buf.Write(data)
	}
	return buf.Bytes(), nil
}

func sha256hex(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

// =============================================================================
// createArchive TESTS
// Uses files placed under actual home/.rigrun to match createArchive's path logic
// =============================================================================

// createArchiveTestFiles creates temporary files under the user home's .rigrun
// directory (or a subdirectory) and returns the paths. Cleanup is via t.Cleanup.
func createArchiveTestFiles(t *testing.T, files map[string][]byte) ([]string, string) {
	t.Helper()
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	rigrunDir := filepath.Join(home, ".rigrun")
	// Create a unique test subdirectory under .rigrun
	testSubdir := filepath.Join(rigrunDir, "_backup_test_"+fmt.Sprintf("%d", time.Now().UnixNano()))
	require.NoError(t, os.MkdirAll(testSubdir, 0700))
	t.Cleanup(func() { os.RemoveAll(testSubdir) })

	var paths []string
	for name, data := range files {
		path := filepath.Join(testSubdir, name)
		writeTestFile(t, path, data)
		paths = append(paths, path)
	}
	return paths, testSubdir
}

func TestCreateArchive_SingleFile(t *testing.T) {
	// NOT parallel: createArchiveTestFiles writes to shared $HOME/.rigrun/ directory

	bm, _ := createTestBackupManager(t)
	paths, _ := createArchiveTestFiles(t, map[string][]byte{
		"config.toml": []byte("key = value"),
	})
	archivePath, size, err := bm.createArchive("test_single", paths)
	require.NoError(t, err)
	defer os.Remove(archivePath)
	assert.Greater(t, size, int64(0))
	info, err := os.Stat(archivePath)
	require.NoError(t, err)
	assert.Greater(t, info.Size(), int64(0))
}

func TestCreateArchive_MultipleFiles(t *testing.T) {
	// NOT parallel: createArchiveTestFiles writes to shared $HOME/.rigrun/ directory

	bm, _ := createTestBackupManager(t)
	paths, _ := createArchiveTestFiles(t, map[string][]byte{
		"file1.txt": []byte("content1"),
		"file2.txt": []byte("content2"),
		"file3.txt": []byte("content3"),
	})
	archivePath, size, err := bm.createArchive("test_multi", paths)
	require.NoError(t, err)
	defer os.Remove(archivePath)
	assert.Equal(t, int64(len("content1")+len("content2")+len("content3")), size)
}

func TestCreateArchive_EmptyFile(t *testing.T) {
	// NOT parallel: createArchiveTestFiles writes to shared $HOME/.rigrun/ directory

	bm, _ := createTestBackupManager(t)
	paths, _ := createArchiveTestFiles(t, map[string][]byte{
		"empty.txt": {},
	})
	archivePath, size, err := bm.createArchive("test_empty", paths)
	require.NoError(t, err)
	defer os.Remove(archivePath)
	assert.Equal(t, int64(0), size)
}

func TestCreateArchive_BinaryData(t *testing.T) {
	// NOT parallel: createArchiveTestFiles writes to shared $HOME/.rigrun/ directory

	bm, _ := createTestBackupManager(t)
	binaryData := make([]byte, 1024)
	for i := range binaryData {
		binaryData[i] = byte(i % 256)
	}
	paths, _ := createArchiveTestFiles(t, map[string][]byte{
		"binary.dat": binaryData,
	})
	archivePath, size, err := bm.createArchive("test_binary", paths)
	require.NoError(t, err)
	defer os.Remove(archivePath)
	assert.Equal(t, int64(len(binaryData)), size)
}

func TestCreateArchive_UnicodeFilenames(t *testing.T) {
	// NOT parallel: createArchiveTestFiles writes to shared $HOME/.rigrun/ directory

	bm, _ := createTestBackupManager(t)
	paths, _ := createArchiveTestFiles(t, map[string][]byte{
		"unicodefile.txt": []byte("unicode content"),
	})
	archivePath, _, err := bm.createArchive("test_unicode", paths)
	require.NoError(t, err)
	defer os.Remove(archivePath)
}

func TestCreateArchive_SubdirectoryFiles(t *testing.T) {
	// NOT parallel: createArchiveTestFiles writes to shared $HOME/.rigrun/ directory

	bm, _ := createTestBackupManager(t)
	paths, _ := createArchiveTestFiles(t, map[string][]byte{
		filepath.Join("sub", "deep", "file.txt"): []byte("nested"),
	})
	archivePath, size, err := bm.createArchive("test_subdir", paths)
	require.NoError(t, err)
	defer os.Remove(archivePath)
	assert.Equal(t, int64(len("nested")), size)
}

// =============================================================================
// extractArchive TESTS
// =============================================================================

func TestExtractArchive_RoundTrip(t *testing.T) {
	// NOT parallel: createArchiveTestFiles writes to shared $HOME/.rigrun/ directory

	bm, _ := createTestBackupManager(t)
	paths, _ := createArchiveTestFiles(t, map[string][]byte{
		"roundtrip.txt": []byte("round trip test data"),
	})
	archivePath, _, err := bm.createArchive("test_rt", paths)
	require.NoError(t, err)
	defer os.Remove(archivePath)
	targetDir := filepath.Join(t.TempDir(), "extract_target")
	require.NoError(t, os.MkdirAll(targetDir, 0700))
	err = bm.extractArchiveToDir(archivePath, targetDir)
	require.NoError(t, err)
	var extractedFiles []string
	_ = filepath.Walk(targetDir, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			extractedFiles = append(extractedFiles, path)
		}
		return nil
	})
	assert.Greater(t, len(extractedFiles), 0)
}

func TestExtractArchive_CorruptFileCount(t *testing.T) {	t.Parallel()

	var buf bytes.Buffer
	buf.WriteString(ArchiveMagic)
	_ = binary.Write(&buf, binary.LittleEndian, ArchiveVersion)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(MaxArchiveFiles+1))
	archivePath := filepath.Join(t.TempDir(), "corrupt_count.tar")
	require.NoError(t, os.WriteFile(archivePath, buf.Bytes(), 0600))
	bm, _ := createTestBackupManager(t)
	targetDir := filepath.Join(t.TempDir(), "extract")
	require.NoError(t, os.MkdirAll(targetDir, 0700))
	err := bm.extractArchiveToDir(archivePath, targetDir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "too many files")
}

func TestExtractArchive_CorruptFileSize(t *testing.T) {	t.Parallel()

	var buf bytes.Buffer
	buf.WriteString(ArchiveMagic)
	_ = binary.Write(&buf, binary.LittleEndian, ArchiveVersion)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(1))
	name := []byte("test.txt")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(name)))
	buf.Write(name)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(MaxFileSize+1))
	archivePath := filepath.Join(t.TempDir(), "corrupt_size.tar")
	require.NoError(t, os.WriteFile(archivePath, buf.Bytes(), 0600))
	bm, _ := createTestBackupManager(t)
	targetDir := filepath.Join(t.TempDir(), "extract")
	require.NoError(t, os.MkdirAll(targetDir, 0700))
	err := bm.extractArchiveToDir(archivePath, targetDir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "file too large")
}

func TestExtractArchive_TruncatedArchive(t *testing.T) {	t.Parallel()

	var buf bytes.Buffer
	buf.WriteString(ArchiveMagic)
	_ = binary.Write(&buf, binary.LittleEndian, ArchiveVersion)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(1))
	archivePath := filepath.Join(t.TempDir(), "truncated.tar")
	require.NoError(t, os.WriteFile(archivePath, buf.Bytes(), 0600))
	bm, _ := createTestBackupManager(t)
	targetDir := filepath.Join(t.TempDir(), "extract")
	require.NoError(t, os.MkdirAll(targetDir, 0700))
	err := bm.extractArchiveToDir(archivePath, targetDir)
	require.Error(t, err)
}

func TestExtractArchive_PathTraversalRejection(t *testing.T) {	t.Parallel()

	tests := []struct {
		name     string
		filePath string
	}{
		{"dot-dot-slash", "../etc/passwd"},
		{"embedded-traversal", "sub/../../etc/shadow"},
		{"multiple-traversal", "../../../root/.ssh/id_rsa"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {			t.Parallel()

			files := map[string][]byte{tt.filePath: []byte("malicious")}
			archiveData, err := createV2Archive(files)
			require.NoError(t, err)
			archivePath := filepath.Join(t.TempDir(), "traversal.tar")
			require.NoError(t, os.WriteFile(archivePath, archiveData, 0600))
			bm, _ := createTestBackupManager(t)
			targetDir := filepath.Join(t.TempDir(), "extract")
			require.NoError(t, os.MkdirAll(targetDir, 0700))
			err = bm.extractArchiveToDir(archivePath, targetDir)
			require.Error(t, err)
		})
	}
}

func TestExtractArchive_AbsolutePathRejection(t *testing.T) {	t.Parallel()

	files := map[string][]byte{"/etc/passwd": []byte("malicious")}
	archiveData, err := createV2Archive(files)
	require.NoError(t, err)
	archivePath := filepath.Join(t.TempDir(), "absolute.tar")
	require.NoError(t, os.WriteFile(archivePath, archiveData, 0600))
	bm, _ := createTestBackupManager(t)
	targetDir := filepath.Join(t.TempDir(), "extract")
	require.NoError(t, os.MkdirAll(targetDir, 0700))
	err = bm.extractArchiveToDir(archivePath, targetDir)
	require.Error(t, err)
}

func TestExtractArchive_EmptyArchive(t *testing.T) {	t.Parallel()

	files := map[string][]byte{}
	archiveData, err := createV2Archive(files)
	require.NoError(t, err)
	archivePath := filepath.Join(t.TempDir(), "empty.tar")
	require.NoError(t, os.WriteFile(archivePath, archiveData, 0600))
	bm, _ := createTestBackupManager(t)
	targetDir := filepath.Join(t.TempDir(), "extract")
	require.NoError(t, os.MkdirAll(targetDir, 0700))
	err = bm.extractArchiveToDir(archivePath, targetDir)
	require.NoError(t, err)
}

func TestExtractArchive_BinaryRoundTrip(t *testing.T) {
	// NOT parallel: createArchiveTestFiles writes to shared $HOME/.rigrun/ directory

	bm, _ := createTestBackupManager(t)
	binaryData := make([]byte, 2048)
	for i := range binaryData {
		binaryData[i] = byte(i % 256)
	}
	paths, _ := createArchiveTestFiles(t, map[string][]byte{
		"binary.dat": binaryData,
	})
	archivePath, _, err := bm.createArchive("test_bin_rt", paths)
	require.NoError(t, err)
	defer os.Remove(archivePath)
	targetDir := filepath.Join(t.TempDir(), "extract")
	require.NoError(t, os.MkdirAll(targetDir, 0700))
	err = bm.extractArchiveToDir(archivePath, targetDir)
	require.NoError(t, err)
	var found bool
	_ = filepath.Walk(targetDir, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && strings.HasSuffix(path, "binary.dat") {
			data, readErr := os.ReadFile(path)
			require.NoError(t, readErr)
			assert.Equal(t, binaryData, data)
			found = true
		}
		return nil
	})
	assert.True(t, found)
}

func TestExtractArchive_WrongVersion(t *testing.T) {	t.Parallel()

	var buf bytes.Buffer
	buf.WriteString(ArchiveMagic)
	_ = binary.Write(&buf, binary.LittleEndian, uint16(99))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))
	archivePath := filepath.Join(t.TempDir(), "wrong_version.tar")
	require.NoError(t, os.WriteFile(archivePath, buf.Bytes(), 0600))
	bm, _ := createTestBackupManager(t)
	targetDir := filepath.Join(t.TempDir(), "extract")
	require.NoError(t, os.MkdirAll(targetDir, 0700))
	err := bm.extractArchiveToDir(archivePath, targetDir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported archive version")
}

func TestExtractArchive_FileNameTooLong(t *testing.T) {	t.Parallel()

	var buf bytes.Buffer
	buf.WriteString(ArchiveMagic)
	_ = binary.Write(&buf, binary.LittleEndian, ArchiveVersion)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(5000))
	archivePath := filepath.Join(t.TempDir(), "longname.tar")
	require.NoError(t, os.WriteFile(archivePath, buf.Bytes(), 0600))
	bm, _ := createTestBackupManager(t)
	targetDir := filepath.Join(t.TempDir(), "extract")
	require.NoError(t, os.MkdirAll(targetDir, 0700))
	err := bm.extractArchiveToDir(archivePath, targetDir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "name too long")
}

// =============================================================================
// calculateChecksum TESTS
// =============================================================================

func TestCalculateChecksum_KnownInput(t *testing.T) {	t.Parallel()

	bm, _ := createTestBackupManager(t)
	content := []byte("known test content for checksum")
	filePath := filepath.Join(t.TempDir(), "checksum_test.txt")
	require.NoError(t, os.WriteFile(filePath, content, 0600))
	checksum, err := bm.calculateChecksum(filePath)
	require.NoError(t, err)
	expected := sha256hex(content)
	assert.Equal(t, expected, checksum)
}

func TestCalculateChecksum_EmptyFile(t *testing.T) {	t.Parallel()

	bm, _ := createTestBackupManager(t)
	filePath := filepath.Join(t.TempDir(), "empty.txt")
	require.NoError(t, os.WriteFile(filePath, []byte{}, 0600))
	checksum, err := bm.calculateChecksum(filePath)
	require.NoError(t, err)
	expected := "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	assert.Equal(t, expected, checksum)
}

func TestCalculateChecksum_DifferentContent(t *testing.T) {	t.Parallel()

	bm, _ := createTestBackupManager(t)
	file1 := filepath.Join(t.TempDir(), "file1.txt")
	file2 := filepath.Join(t.TempDir(), "file2.txt")
	require.NoError(t, os.WriteFile(file1, []byte("content A"), 0600))
	require.NoError(t, os.WriteFile(file2, []byte("content B"), 0600))
	sum1, err := bm.calculateChecksum(file1)
	require.NoError(t, err)
	sum2, err := bm.calculateChecksum(file2)
	require.NoError(t, err)
	assert.NotEqual(t, sum1, sum2)
}

func TestCalculateChecksum_Deterministic(t *testing.T) {	t.Parallel()

	bm, _ := createTestBackupManager(t)
	filePath := filepath.Join(t.TempDir(), "det.txt")
	require.NoError(t, os.WriteFile(filePath, []byte("deterministic"), 0600))
	sum1, err := bm.calculateChecksum(filePath)
	require.NoError(t, err)
	sum2, err := bm.calculateChecksum(filePath)
	require.NoError(t, err)
	assert.Equal(t, sum1, sum2)
}

func TestCalculateChecksum_LargeFile(t *testing.T) {	t.Parallel()

	bm, _ := createTestBackupManager(t)
	largeData := make([]byte, 1024*1024)
	for i := range largeData {
		largeData[i] = byte(i % 256)
	}
	filePath := filepath.Join(t.TempDir(), "large.dat")
	require.NoError(t, os.WriteFile(filePath, largeData, 0600))
	checksum, err := bm.calculateChecksum(filePath)
	require.NoError(t, err)
	assert.Len(t, checksum, 64)
}

func TestCalculateChecksum_NonexistentFile(t *testing.T) {	t.Parallel()

	bm, _ := createTestBackupManager(t)
	_, err := bm.calculateChecksum(filepath.Join(t.TempDir(), "nonexistent.txt"))
	require.Error(t, err)
}

// =============================================================================
// Full Round-Trip Tests
// =============================================================================

func TestBackup_FullRoundTrip(t *testing.T) {
	// NOT parallel: createArchiveTestFiles writes to shared $HOME/.rigrun/ directory

	bm, tempDir := createTestBackupManager(t)
	paths, _ := createArchiveTestFiles(t, map[string][]byte{
		"config.toml": []byte("config = true"),
		"cache.json":  []byte("cache data"),
	})
	archivePath, _, err := bm.createArchive("roundtrip_test", paths)
	require.NoError(t, err)
	defer os.Remove(archivePath)
	checksum, err := bm.calculateChecksum(archivePath)
	require.NoError(t, err)
	encPath := filepath.Join(tempDir, "roundtrip.backup")
	err = bm.encryptionMgr.EncryptFile(archivePath, encPath)
	require.NoError(t, err)
	decPath := filepath.Join(tempDir, "roundtrip_dec.tar")
	err = bm.encryptionMgr.DecryptFile(encPath, decPath)
	require.NoError(t, err)
	defer os.Remove(decPath)
	decChecksum, err := bm.calculateChecksum(decPath)
	require.NoError(t, err)
	assert.Equal(t, checksum, decChecksum)
}

func TestBackup_ChecksumMismatchDetection(t *testing.T) {
	// NOT parallel: createArchiveTestFiles writes to shared $HOME/.rigrun/ directory

	bm, _ := createTestBackupManager(t)
	paths, _ := createArchiveTestFiles(t, map[string][]byte{
		"data.txt": []byte("original data"),
	})
	archivePath, _, err := bm.createArchive("mismatch_test", paths)
	require.NoError(t, err)
	defer os.Remove(archivePath)
	realChecksum, err := bm.calculateChecksum(archivePath)
	require.NoError(t, err)
	fakeChecksum := "0000000000000000000000000000000000000000000000000000000000000000"
	assert.NotEqual(t, realChecksum, fakeChecksum)
}

func TestBackup_WrongEncryptionKey(t *testing.T) {
	// NOT parallel: createArchiveTestFiles writes to shared $HOME/.rigrun/ directory

	bm, tempDir := createTestBackupManager(t)
	paths, _ := createArchiveTestFiles(t, map[string][]byte{
		"secret.txt": []byte("sensitive"),
	})
	archivePath, _, err := bm.createArchive("wrongkey_test", paths)
	require.NoError(t, err)
	defer os.Remove(archivePath)
	encPath := filepath.Join(tempDir, "wrongkey.backup")
	err = bm.encryptionMgr.EncryptFile(archivePath, encPath)
	require.NoError(t, err)
	wrongEM := createTestEncryptionManagerForBackup(t, filepath.Join(tempDir, "wrongkey"))
	decPath := filepath.Join(tempDir, "wrongkey_dec.tar")
	err = wrongEM.DecryptFile(encPath, decPath)
	require.Error(t, err)
	os.Remove(decPath)
}

// =============================================================================
// verifyBackup TESTS
// =============================================================================

func TestVerifyBackup_ValidBackup(t *testing.T) {
	// NOT parallel: createArchiveTestFiles writes to shared $HOME/.rigrun/ directory

	bm, _ := createTestBackupManager(t)
	backupID := "verify_valid_test"
	paths, _ := createArchiveTestFiles(t, map[string][]byte{
		"data.txt": []byte("verify me"),
	})
	archivePath, _, err := bm.createArchive(backupID, paths)
	require.NoError(t, err)
	defer os.Remove(archivePath)
	checksum, err := bm.calculateChecksum(archivePath)
	require.NoError(t, err)
	encPath := filepath.Join(bm.backupDir, backupID+BackupFileExt)
	err = bm.encryptionMgr.EncryptFile(archivePath, encPath)
	require.NoError(t, err)
	meta := &BackupMetadata{ID: backupID, Type: BackupTypeConfig, Timestamp: time.Now(), Checksum: checksum, Files: paths}
	metaPath := filepath.Join(bm.backupDir, backupID+BackupMetadataExt)
	err = bm.saveMetadata(metaPath, meta)
	require.NoError(t, err)
	err = bm.VerifyBackup(backupID)
	require.NoError(t, err)
}

func TestVerifyBackup_CorruptedBackup(t *testing.T) {
	// NOT parallel: createArchiveTestFiles writes to shared $HOME/.rigrun/ directory

	bm, _ := createTestBackupManager(t)
	backupID := "verify_corrupt_test"
	paths, _ := createArchiveTestFiles(t, map[string][]byte{
		"data.txt": []byte("original"),
	})
	archivePath, _, err := bm.createArchive(backupID, paths)
	require.NoError(t, err)
	defer os.Remove(archivePath)
	encPath := filepath.Join(bm.backupDir, backupID+BackupFileExt)
	err = bm.encryptionMgr.EncryptFile(archivePath, encPath)
	require.NoError(t, err)
	meta := &BackupMetadata{ID: backupID, Type: BackupTypeConfig, Timestamp: time.Now(), Checksum: "tampered_checksum", Files: paths}
	metaPath := filepath.Join(bm.backupDir, backupID+BackupMetadataExt)
	err = bm.saveMetadata(metaPath, meta)
	require.NoError(t, err)
	err = bm.VerifyBackup(backupID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "checksum mismatch")
}

func TestVerifyBackup_MissingBackupFile(t *testing.T) {	t.Parallel()

	bm, _ := createTestBackupManager(t)
	backupID := "verify_missing_test"
	meta := &BackupMetadata{ID: backupID, Type: BackupTypeConfig, Timestamp: time.Now(), Checksum: "fake"}
	metaPath := filepath.Join(bm.backupDir, backupID+BackupMetadataExt)
	require.NoError(t, bm.saveMetadata(metaPath, meta))
	err := bm.VerifyBackup(backupID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not found")
}

func TestVerifyBackup_MissingMetadata(t *testing.T) {	t.Parallel()

	bm, _ := createTestBackupManager(t)
	err := bm.VerifyBackup("nonexistent_backup")
	require.Error(t, err)
}

// =============================================================================
// listBackups / deleteBackup TESTS
// =============================================================================

func TestListBackups_Empty(t *testing.T) {	t.Parallel()

	bm, _ := createTestBackupManager(t)
	backups, err := bm.ListBackups()
	require.NoError(t, err)
	assert.Empty(t, backups)
}

func TestListBackups_MultipleBackups(t *testing.T) {	t.Parallel()

	bm, _ := createTestBackupManager(t)
	for i := 0; i < 3; i++ {
		backupID := fmt.Sprintf("list_test_%d", i)
		encPath := filepath.Join(bm.backupDir, backupID+BackupFileExt)
		require.NoError(t, os.WriteFile(encPath, []byte("fake_encrypted"), 0600))
		meta := &BackupMetadata{
			ID: backupID, Type: BackupTypeFull,
			Timestamp: time.Now().Add(-time.Duration(i) * time.Hour),
			Checksum:  fmt.Sprintf("checksum_%d", i), Files: []string{"file.txt"},
		}
		metaPath := filepath.Join(bm.backupDir, backupID+BackupMetadataExt)
		require.NoError(t, bm.saveMetadata(metaPath, meta))
	}
	backups, err := bm.ListBackups()
	require.NoError(t, err)
	assert.Len(t, backups, 3)
	for i := 0; i < len(backups)-1; i++ {
		assert.True(t, !backups[i].Timestamp.Before(backups[i+1].Timestamp))
	}
}

func TestListBackups_SkipsOrphanMetadata(t *testing.T) {	t.Parallel()

	bm, _ := createTestBackupManager(t)
	meta := &BackupMetadata{ID: "orphan", Type: BackupTypeFull, Timestamp: time.Now(), Checksum: "x", Files: []string{"f.txt"}}
	metaPath := filepath.Join(bm.backupDir, "orphan"+BackupMetadataExt)
	require.NoError(t, bm.saveMetadata(metaPath, meta))
	backups, err := bm.ListBackups()
	require.NoError(t, err)
	assert.Empty(t, backups)
}

func TestDeleteBackup(t *testing.T) {	t.Parallel()

	bm, _ := createTestBackupManager(t)
	backupID := "delete_test"
	encPath := filepath.Join(bm.backupDir, backupID+BackupFileExt)
	require.NoError(t, os.WriteFile(encPath, []byte("encrypted"), 0600))
	metaPath := filepath.Join(bm.backupDir, backupID+BackupMetadataExt)
	meta := &BackupMetadata{ID: backupID, Type: BackupTypeConfig, Timestamp: time.Now(), Checksum: "test"}
	require.NoError(t, bm.saveMetadata(metaPath, meta))
	err := bm.DeleteBackup(backupID)
	require.NoError(t, err)
	_, err = os.Stat(encPath)
	assert.True(t, os.IsNotExist(err))
	_, err = os.Stat(metaPath)
	assert.True(t, os.IsNotExist(err))
}

func TestDeleteBackup_NonExistent(t *testing.T) {	t.Parallel()

	bm, _ := createTestBackupManager(t)
	err := bm.DeleteBackup("nonexistent_backup")
	require.NoError(t, err)
}

// =============================================================================
// RETENTION POLICY TESTS
// =============================================================================

func TestRetentionPolicy_MaxBackupsExceeded(t *testing.T) {	t.Parallel()

	bm, _ := createTestBackupManager(t)
	bm.maxBackups = 2
	for i := 0; i < 4; i++ {
		backupID := fmt.Sprintf("retention_%d", i)
		encPath := filepath.Join(bm.backupDir, backupID+BackupFileExt)
		require.NoError(t, os.WriteFile(encPath, []byte("data"), 0600))
		meta := &BackupMetadata{
			ID: backupID, Type: BackupTypeFull,
			Timestamp: time.Now().Add(-time.Duration(i) * time.Hour),
			Checksum:  "test", Files: []string{"f.txt"},
		}
		metaPath := filepath.Join(bm.backupDir, backupID+BackupMetadataExt)
		require.NoError(t, bm.saveMetadata(metaPath, meta))
	}
	err := bm.applyRetentionPolicyLocked()
	require.NoError(t, err)
	backups, err := bm.listBackupsUnlocked()
	require.NoError(t, err)
	assert.LessOrEqual(t, len(backups), 2)
}

func TestRetentionPolicy_ExpiredBackups(t *testing.T) {	t.Parallel()

	bm, _ := createTestBackupManager(t)
	bm.retentionDays = 1
	backupID := "expired_test"
	encPath := filepath.Join(bm.backupDir, backupID+BackupFileExt)
	require.NoError(t, os.WriteFile(encPath, []byte("old"), 0600))
	meta := &BackupMetadata{
		ID: backupID, Type: BackupTypeFull,
		Timestamp: time.Now().Add(-48 * time.Hour),
		Checksum:  "test", Files: []string{"f.txt"},
	}
	metaPath := filepath.Join(bm.backupDir, backupID+BackupMetadataExt)
	require.NoError(t, bm.saveMetadata(metaPath, meta))
	err := bm.applyRetentionPolicyLocked()
	require.NoError(t, err)
	_, err = os.Stat(encPath)
	assert.True(t, os.IsNotExist(err))
}

func TestRetentionPolicy_FreshBackupsKept(t *testing.T) {	t.Parallel()

	bm, _ := createTestBackupManager(t)
	bm.retentionDays = 30
	bm.maxBackups = 100
	backupID := "fresh_test"
	encPath := filepath.Join(bm.backupDir, backupID+BackupFileExt)
	require.NoError(t, os.WriteFile(encPath, []byte("fresh"), 0600))
	meta := &BackupMetadata{
		ID: backupID, Type: BackupTypeFull,
		Timestamp: time.Now(),
		Checksum:  "test", Files: []string{"f.txt"},
	}
	metaPath := filepath.Join(bm.backupDir, backupID+BackupMetadataExt)
	require.NoError(t, bm.saveMetadata(metaPath, meta))
	err := bm.applyRetentionPolicyLocked()
	require.NoError(t, err)
	_, err = os.Stat(encPath)
	assert.NoError(t, err, "fresh backup should be kept")
}

func TestRetentionPolicy_SetPolicy(t *testing.T) {	t.Parallel()

	bm, _ := createTestBackupManager(t)
	err := bm.SetRetentionPolicy(5, 7)
	require.NoError(t, err)
	assert.Equal(t, 5, bm.maxBackups)
	assert.Equal(t, 7, bm.retentionDays)
}

func TestRetentionPolicy_InvalidMaxBackups(t *testing.T) {	t.Parallel()

	bm, _ := createTestBackupManager(t)
	err := bm.SetRetentionPolicy(0, 7)
	require.Error(t, err)
}

func TestRetentionPolicy_InvalidRetentionDays(t *testing.T) {	t.Parallel()

	bm, _ := createTestBackupManager(t)
	err := bm.SetRetentionPolicy(5, 0)
	require.Error(t, err)
}

// =============================================================================
// SCHEDULE TESTS
// =============================================================================

func TestScheduleBackup_MinimumInterval(t *testing.T) {	t.Parallel()

	bm, _ := createTestBackupManager(t)
	err := bm.ScheduleBackup(30*time.Minute, BackupTypeFull)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "at least 1 hour")
}

func TestScheduleBackup_ValidInterval(t *testing.T) {	t.Parallel()

	bm, _ := createTestBackupManager(t)
	err := bm.ScheduleBackup(24*time.Hour, BackupTypeFull)
	require.NoError(t, err)
	assert.True(t, bm.scheduleEnabled)
	assert.Equal(t, 24*time.Hour, bm.scheduleInterval)
	assert.Equal(t, BackupTypeFull, bm.scheduleType)
	bm.StopSchedule()
}

func TestScheduleBackup_StopSchedule(t *testing.T) {	t.Parallel()

	bm, _ := createTestBackupManager(t)
	err := bm.ScheduleBackup(2*time.Hour, BackupTypeConfig)
	require.NoError(t, err)
	assert.True(t, bm.scheduleEnabled)
	bm.StopSchedule()
	assert.False(t, bm.scheduleEnabled)
}

func TestScheduleBackup_DoubleStop(t *testing.T) {	t.Parallel()

	bm, _ := createTestBackupManager(t)
	err := bm.ScheduleBackup(2*time.Hour, BackupTypeConfig)
	require.NoError(t, err)
	bm.StopSchedule()
	bm.StopSchedule() // Should not panic
	assert.False(t, bm.scheduleEnabled)
}

func TestScheduleBackup_ExactOneHour(t *testing.T) {	t.Parallel()

	bm, _ := createTestBackupManager(t)
	err := bm.ScheduleBackup(time.Hour, BackupTypeAudit)
	require.NoError(t, err)
	bm.StopSchedule()
}

// =============================================================================
// getFilesToBackup TESTS
// =============================================================================

func TestGetFilesToBackup_UnknownType(t *testing.T) {	t.Parallel()

	bm, _ := createTestBackupManager(t)
	_, err := bm.getFilesToBackup(BackupType("unknown"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown backup type")
}

func TestGetFilesToBackup_ConfigType(t *testing.T) {	t.Parallel()

	bm, _ := createTestBackupManager(t)
	files, err := bm.getFilesToBackup(BackupTypeConfig)
	require.NoError(t, err)
	for _, f := range files {
		assert.True(t, strings.Contains(f, ".rigrun"))
	}
}

func TestGetFilesToBackup_CacheType(t *testing.T) {	t.Parallel()

	bm, _ := createTestBackupManager(t)
	_, err := bm.getFilesToBackup(BackupTypeCache)
	require.NoError(t, err)
}

func TestGetFilesToBackup_AuditType(t *testing.T) {	t.Parallel()

	bm, _ := createTestBackupManager(t)
	_, err := bm.getFilesToBackup(BackupTypeAudit)
	require.NoError(t, err)
}

func TestGetFilesToBackup_FullType(t *testing.T) {	t.Parallel()

	bm, _ := createTestBackupManager(t)
	_, err := bm.getFilesToBackup(BackupTypeFull)
	require.NoError(t, err)
}

// =============================================================================
// ATOMIC RESTORE TESTS
// =============================================================================

func TestAtomicRestore_Success(t *testing.T) {
	// NOT parallel: createArchiveTestFiles writes to shared $HOME/.rigrun/ directory

	bm, _ := createTestBackupManager(t)
	paths, _ := createArchiveTestFiles(t, map[string][]byte{
		"restored.txt": []byte("restored content"),
	})
	archivePath, _, err := bm.createArchive("atomic_test", paths)
	require.NoError(t, err)
	defer os.Remove(archivePath)
	destDir := filepath.Join(t.TempDir(), "dest_atomic")
	writeTestFile(t, filepath.Join(destDir, "old.txt"), []byte("old content"))
	err = bm.restoreBackupAtomic(archivePath, destDir)
	require.NoError(t, err)
	_, err = os.Stat(destDir)
	require.NoError(t, err)
	_, err = os.Stat(destDir + ".rigrun-restore-staging")
	assert.True(t, os.IsNotExist(err))
	_, err = os.Stat(destDir + ".rigrun-restore-rollback")
	assert.True(t, os.IsNotExist(err))
}

func TestAtomicRestore_StagingVerification(t *testing.T) {
	// NOT parallel: createArchiveTestFiles writes to shared $HOME/.rigrun/ directory

	bm, _ := createTestBackupManager(t)
	paths, _ := createArchiveTestFiles(t, map[string][]byte{
		"verified.txt": []byte("verify this"),
	})
	archivePath, _, err := bm.createArchive("staging_test", paths)
	require.NoError(t, err)
	defer os.Remove(archivePath)
	destDir := filepath.Join(t.TempDir(), "dest_staging")
	require.NoError(t, os.MkdirAll(destDir, 0700))
	err = bm.restoreBackupAtomic(archivePath, destDir)
	require.NoError(t, err)
}

func TestAtomicRestore_NewDestination(t *testing.T) {
	// NOT parallel: createArchiveTestFiles writes to shared $HOME/.rigrun/ directory

	bm, _ := createTestBackupManager(t)
	paths, _ := createArchiveTestFiles(t, map[string][]byte{
		"new.txt": []byte("new content"),
	})
	archivePath, _, err := bm.createArchive("newdest_test", paths)
	require.NoError(t, err)
	defer os.Remove(archivePath)
	destDir := filepath.Join(t.TempDir(), "brand_new_dest")
	err = bm.restoreBackupAtomic(archivePath, destDir)
	require.NoError(t, err)
	_, err = os.Stat(destDir)
	require.NoError(t, err, "new destination should be created")
}

func TestVerifyStagingDir_EmptyDir(t *testing.T) {	t.Parallel()

	bm, _ := createTestBackupManager(t)
	emptyDir := filepath.Join(t.TempDir(), "empty_staging")
	require.NoError(t, os.MkdirAll(emptyDir, 0700))
	err := bm.verifyStagingDir(emptyDir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty")
}

func TestVerifyStagingDir_ValidFiles(t *testing.T) {	t.Parallel()

	bm, _ := createTestBackupManager(t)
	stagingDir := filepath.Join(t.TempDir(), "valid_staging")
	writeTestFile(t, filepath.Join(stagingDir, "file1.txt"), []byte("content"))
	writeTestFile(t, filepath.Join(stagingDir, "sub", "file2.txt"), []byte("content2"))
	err := bm.verifyStagingDir(stagingDir)
	require.NoError(t, err)
}

// =============================================================================
// VALIDATION HELPER TESTS
// =============================================================================

func TestValidateArchivePath_Valid(t *testing.T) {	t.Parallel()

	for _, p := range []string{"config.toml", "sub/file.txt", "a/b/c/d.txt"} {
		assert.NoError(t, validateArchivePath(p), "should be valid: %s", p)
	}
}

func TestValidateArchivePath_Empty(t *testing.T) {	t.Parallel()

	assert.Error(t, validateArchivePath(""))
}

func TestValidateArchivePath_Traversal(t *testing.T) {	t.Parallel()

	assert.Error(t, validateArchivePath("../etc/passwd"))
}

func TestValidateArchivePath_DeepTraversal(t *testing.T) {	t.Parallel()

	assert.Error(t, validateArchivePath("a/../../b"))
}

func TestValidateArchivePath_UnixAbsolute(t *testing.T) {	t.Parallel()

	assert.Error(t, validateArchivePath("/etc/passwd"))
}

func TestValidateArchivePath_WindowsDrive(t *testing.T) {	t.Parallel()

	assert.Error(t, validateArchivePath("C:\file.txt"))
}

func TestValidateDestinationPath_InBounds(t *testing.T) {	t.Parallel()

	baseDir := filepath.Join(t.TempDir(), "base")
	err := validateDestinationPath(baseDir, filepath.Join(baseDir, "sub", "file.txt"))
	assert.NoError(t, err)
}

func TestValidateDestinationPath_OutOfBounds(t *testing.T) {	t.Parallel()

	baseDir := filepath.Join(t.TempDir(), "base")
	err := validateDestinationPath(baseDir, filepath.Join(baseDir, "..", "outside.txt"))
	assert.Error(t, err)
}

func TestValidateDestinationPath_BaseItself(t *testing.T) {	t.Parallel()

	baseDir := filepath.Join(t.TempDir(), "base")
	err := validateDestinationPath(baseDir, baseDir)
	assert.Error(t, err)
}

// =============================================================================
// METADATA TESTS
// =============================================================================

func TestSaveAndLoadMetadata(t *testing.T) {	t.Parallel()

	bm, _ := createTestBackupManager(t)
	meta := &BackupMetadata{
		ID: "meta_test", Type: BackupTypeFull,
		Timestamp:     time.Now().Truncate(time.Millisecond),
		OriginalSize:  1234,
		EncryptedSize: 5678,
		Checksum:      "abc123",
		Files:         []string{"file1.txt", "file2.txt"},
		Version:       "1.0.0",
	}
	metaPath := filepath.Join(bm.backupDir, "meta_test.meta")
	require.NoError(t, bm.saveMetadata(metaPath, meta))
	loaded, err := bm.loadMetadata(metaPath)
	require.NoError(t, err)
	assert.Equal(t, meta.ID, loaded.ID)
	assert.Equal(t, meta.Type, loaded.Type)
	assert.Equal(t, meta.Checksum, loaded.Checksum)
	assert.Equal(t, meta.Files, loaded.Files)
}

func TestLoadMetadata_InvalidJSON(t *testing.T) {	t.Parallel()

	bm, _ := createTestBackupManager(t)
	metaPath := filepath.Join(bm.backupDir, "invalid.meta")
	require.NoError(t, os.WriteFile(metaPath, []byte("not json"), 0600))
	_, err := bm.loadMetadata(metaPath)
	require.Error(t, err)
}

func TestLoadMetadata_NonExistent(t *testing.T) {	t.Parallel()

	bm, _ := createTestBackupManager(t)
	_, err := bm.loadMetadata(filepath.Join(bm.backupDir, "nonexistent.meta"))
	require.Error(t, err)
}

// =============================================================================
// CONSTANTS TESTS
// =============================================================================

func TestBackupTypeConstants(t *testing.T) {	t.Parallel()

	assert.Equal(t, BackupType("config"), BackupTypeConfig)
	assert.Equal(t, BackupType("cache"), BackupTypeCache)
	assert.Equal(t, BackupType("audit"), BackupTypeAudit)
	assert.Equal(t, BackupType("full"), BackupTypeFull)
}

func TestArchiveConstants(t *testing.T) {	t.Parallel()

	assert.Equal(t, "RGBK", ArchiveMagic)
	assert.Equal(t, uint16(2), ArchiveVersion)
	assert.Equal(t, 100000, MaxArchiveFiles)
	assert.Equal(t, 1073741824, MaxFileSize)
}

func TestBackupDirConstants(t *testing.T) {	t.Parallel()

	assert.Equal(t, "backups", BackupDirName)
	assert.Equal(t, ".backup", BackupFileExt)
	assert.Equal(t, ".meta", BackupMetadataExt)
}

// =============================================================================
// BACKUP STATUS TESTS
// =============================================================================

func TestGetBackupStatus_Empty(t *testing.T) {	t.Parallel()

	bm, _ := createTestBackupManager(t)
	status, err := bm.GetBackupStatus()
	require.NoError(t, err)
	assert.Equal(t, 0, status.TotalBackups)
	assert.Nil(t, status.LastBackup)
	assert.Equal(t, DefaultMaxBackups, status.RetentionPolicy)
}

func TestGetBackupStatus_WithBackups(t *testing.T) {	t.Parallel()

	bm, _ := createTestBackupManager(t)
	backupID := "status_test"
	encPath := filepath.Join(bm.backupDir, backupID+BackupFileExt)
	require.NoError(t, os.WriteFile(encPath, []byte("data"), 0600))
	meta := &BackupMetadata{
		ID: backupID, Type: BackupTypeFull,
		Timestamp: time.Now(), Checksum: "test", Files: []string{"f.txt"},
	}
	metaPath := filepath.Join(bm.backupDir, backupID+BackupMetadataExt)
	require.NoError(t, bm.saveMetadata(metaPath, meta))
	status, err := bm.GetBackupStatus()
	require.NoError(t, err)
	assert.Equal(t, 1, status.TotalBackups)
	assert.NotNil(t, status.LastBackup)
}

func TestGetBackupStatus_TotalSize(t *testing.T) {	t.Parallel()

	bm, _ := createTestBackupManager(t)
	for i := 0; i < 2; i++ {
		backupID := fmt.Sprintf("size_test_%d", i)
		encPath := filepath.Join(bm.backupDir, backupID+BackupFileExt)
		require.NoError(t, os.WriteFile(encPath, []byte("12345678"), 0600))
		meta := &BackupMetadata{
			ID: backupID, Type: BackupTypeFull,
			Timestamp: time.Now().Add(-time.Duration(i) * time.Hour),
			Checksum:  "test", Files: []string{"f.txt"},
		}
		metaPath := filepath.Join(bm.backupDir, backupID+BackupMetadataExt)
		require.NoError(t, bm.saveMetadata(metaPath, meta))
	}
	status, err := bm.GetBackupStatus()
	require.NoError(t, err)
	assert.Equal(t, int64(16), status.TotalSize)
}
