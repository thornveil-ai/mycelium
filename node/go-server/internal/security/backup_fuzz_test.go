// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package security

import (
	"os"
	"path/filepath"
	"testing"
)

// FuzzExtractArchive tests extractArchiveToDir with fuzzed/corrupt archive data.
func FuzzExtractArchive(f *testing.F) {
	validArchive, err := createV2Archive(map[string][]byte{
		"test.txt": []byte("hello world"),
	})
	if err != nil {
		f.Fatalf("failed to create seed archive: %v", err)
	}
	f.Add(validArchive)

	emptyArchive, err := createV2Archive(map[string][]byte{})
	if err != nil {
		f.Fatalf("failed to create empty seed archive: %v", err)
	}
	f.Add(emptyArchive)

	f.Add([]byte("RGBK"))
	f.Add([]byte{0x00, 0x01, 0x02, 0xff, 0xfe, 0xfd})
	f.Add([]byte("1\ntest.txt\n5\nhello"))

	f.Fuzz(func(t *testing.T, data []byte) {
		tempDir := t.TempDir()
		archivePath := filepath.Join(tempDir, "fuzzed.tar")
		if err := os.WriteFile(archivePath, data, 0600); err != nil {
			return
		}
		targetDir := filepath.Join(tempDir, "extract")
		if err := os.MkdirAll(targetDir, 0700); err != nil {
			return
		}
		bm := &BackupManager{backupDir: tempDir}
		_ = bm.extractArchiveToDir(archivePath, targetDir)
	})
}

// FuzzValidateArchivePath tests validateArchivePath with fuzzed path strings.
func FuzzValidateArchivePath(f *testing.F) {
	f.Add("config.toml")
	f.Add("../etc/passwd")
	f.Add("/etc/passwd")
	f.Add("")
	f.Add("a/b/c/d.txt")
	f.Add(`..\..\windows\system32`)
	f.Add("normal/../../escape")

	f.Fuzz(func(t *testing.T, path string) {
		_ = validateArchivePath(path)
	})
}
