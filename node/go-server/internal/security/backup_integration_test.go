// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package security

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// =============================================================================
// INTEGRATION TESTS: Full backup/restore cycle
// =============================================================================

func TestIntegration_BackupRestoreCycle(t *testing.T) {
	bm, tempDir := createTestBackupManager(t)

	originals := map[string][]byte{
		"config.toml":                    []byte("[settings]\ntier = \"local\"\n"),
		"cache.json":                     []byte("{\"conversations\": []}"),
		filepath.Join("sub", "nest.txt"): []byte("nested file content"),
		"binary.dat":                     makeBinaryTestData(4096),
		"empty.txt":                      {},
	}

	paths, _ := createArchiveTestFiles(t, originals)

	archivePath, _, err := bm.createArchive("integration_test", paths)
	require.NoError(t, err)
	defer os.Remove(archivePath)

	checksum, err := bm.calculateChecksum(archivePath)
	require.NoError(t, err)
	assert.Len(t, checksum, 64)

	encPath := filepath.Join(tempDir, "integration.backup")
	err = bm.encryptionMgr.EncryptFile(archivePath, encPath)
	require.NoError(t, err)

	decPath := filepath.Join(tempDir, "integration_dec.tar")
	err = bm.encryptionMgr.DecryptFile(encPath, decPath)
	require.NoError(t, err)
	defer os.Remove(decPath)

	decChecksum, err := bm.calculateChecksum(decPath)
	require.NoError(t, err)
	assert.Equal(t, checksum, decChecksum)

	restoreDir := filepath.Join(tempDir, "restored")
	require.NoError(t, os.MkdirAll(restoreDir, 0700))
	err = bm.extractArchiveToDir(decPath, restoreDir)
	require.NoError(t, err)

	for name, expectedData := range originals {
		restoredPath := findRestoredFile(t, restoreDir, filepath.Base(name))
		if restoredPath == "" {
			t.Errorf("restored file not found: %s", name)
			continue
		}
		actualData, err := os.ReadFile(restoredPath)
		require.NoError(t, err)
		assert.Equal(t, expectedData, actualData, "byte mismatch for: %s", name)
	}
}

func TestIntegration_AtomicRestoreCycle(t *testing.T) {
	bm, _ := createTestBackupManager(t)

	paths, _ := createArchiveTestFiles(t, map[string][]byte{
		"important.txt": []byte("critical data"),
		"config.toml":   []byte("key = val"),
	})

	archivePath, _, err := bm.createArchive("atomic_integration", paths)
	require.NoError(t, err)
	defer os.Remove(archivePath)

	destDir := filepath.Join(t.TempDir(), "atomic_dest")
	writeTestFile(t, filepath.Join(destDir, "existing.txt"), []byte("existing"))

	err = bm.restoreBackupAtomic(archivePath, destDir)
	require.NoError(t, err)

	_, err = os.Stat(destDir)
	require.NoError(t, err)
	_, err = os.Stat(destDir + ".rigrun-restore-staging")
	assert.True(t, os.IsNotExist(err))
	_, err = os.Stat(destDir + ".rigrun-restore-rollback")
	assert.True(t, os.IsNotExist(err))
}

func TestIntegration_EncryptDecryptRoundTrip(t *testing.T) {
	bm, tempDir := createTestBackupManager(t)

	original := []byte("This is sensitive backup data that must survive encryption round-trip")
	srcPath := filepath.Join(tempDir, "original.dat")
	require.NoError(t, os.WriteFile(srcPath, original, 0600))

	encPath := filepath.Join(tempDir, "encrypted.dat")
	err := bm.encryptionMgr.EncryptFile(srcPath, encPath)
	require.NoError(t, err)

	encData, err := os.ReadFile(encPath)
	require.NoError(t, err)
	assert.NotEqual(t, original, encData)

	decPath := filepath.Join(tempDir, "decrypted.dat")
	err = bm.encryptionMgr.DecryptFile(encPath, decPath)
	require.NoError(t, err)

	decData, err := os.ReadFile(decPath)
	require.NoError(t, err)
	assert.Equal(t, original, decData)
}

// =============================================================================
// HELPERS
// =============================================================================

func makeBinaryTestData(size int) []byte {
	data := make([]byte, size)
	for i := range data {
		data[i] = byte(i % 256)
	}
	return data
}

func findRestoredFile(t *testing.T, baseDir, name string) string {
	t.Helper()
	var found string
	_ = filepath.Walk(baseDir, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && filepath.Base(path) == name {
			found = path
		}
		return nil
	})
	return found
}
