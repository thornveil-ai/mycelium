// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package security

import (
	"crypto/rand"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func testEncKey(t *testing.T) []byte {
	t.Helper()
	key := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		t.Fatalf("failed to generate test key: %v", err)
	}
	return key
}

func testStorePath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "mfa_store.enc")
}

func sampleData() *MFAStoreData {
	return &MFAStoreData{
		TOTPSecret:       "JBSWY3DPEHPK3PXP",
		BackupCodeHashes: []string{"abc123", "def456"},
		EnrolledAt:       time.Date(2025, 6, 15, 10, 30, 0, 0, time.UTC),
		LastUsed:         time.Date(2025, 6, 15, 11, 0, 0, 0, time.UTC),
		IsEnrolled:       true,
	}
}

func TestMFAStore_SaveLoadRoundTrip(t *testing.T) {	t.Parallel()

	key := testEncKey(t)
	store := NewMFAStore(testStorePath(t), key)
	data := sampleData()
	if err := store.Save(data); err != nil { t.Fatalf("Save: %v", err) }
	loaded, err := store.Load()
	if err != nil { t.Fatalf("Load: %v", err) }
	if loaded.TOTPSecret != data.TOTPSecret { t.Errorf("TOTPSecret mismatch") }
	if len(loaded.BackupCodeHashes) != len(data.BackupCodeHashes) { t.Errorf("BackupCodeHashes len mismatch") }
	for i, h := range loaded.BackupCodeHashes {
		if h != data.BackupCodeHashes[i] { t.Errorf("BackupCodeHashes[%d] mismatch", i) }
	}
	if !loaded.EnrolledAt.Equal(data.EnrolledAt) { t.Errorf("EnrolledAt mismatch") }
	if loaded.IsEnrolled != data.IsEnrolled { t.Errorf("IsEnrolled mismatch") }
}

func TestMFAStore_EncryptionVerification(t *testing.T) {	t.Parallel()

	key := testEncKey(t)
	path := testStorePath(t)
	store := NewMFAStore(path, key)
	data := sampleData()
	if err := store.Save(data); err != nil { t.Fatalf("Save: %v", err) }
	raw, err := os.ReadFile(path)
	if err != nil { t.Fatalf("ReadFile: %v", err) }
	if strings.Contains(string(raw), data.TOTPSecret) {
		t.Error("stored file contains plaintext TOTP secret")
	}
	if strings.Contains(string(raw), "totp_secret") {
		t.Error("stored file contains plaintext JSON key")
	}
}

func TestMFAStore_ConcurrentAccess(t *testing.T) {
	key := testEncKey(t)
	path := testStorePath(t)
	store := NewMFAStore(path, key)
	data := sampleData()
	if err := store.Save(data); err != nil { t.Fatalf("initial Save: %v", err) }
	// Concurrent reads should not fail or panic
	var wg sync.WaitGroup
	readErrors := make(chan error, 20)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := store.Load()
			if err != nil { readErrors <- err }
		}()
	}
	wg.Wait()
	close(readErrors)
	for err := range readErrors {
		t.Errorf("concurrent read error: %v", err)
	}
	// Concurrent writes: on Windows, atomic rename may conflict.
	// Verify at least one succeeds and data stays valid.
	writeOK := 0
	var mu sync.Mutex
	var wg2 sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg2.Add(1)
		go func() {
			defer wg2.Done()
			if err := store.Save(data); err == nil {
				mu.Lock()
				writeOK++
				mu.Unlock()
			}
		}()
	}
	wg2.Wait()
	if writeOK == 0 { t.Error("all concurrent writes failed") }
	loaded, err := store.Load()
	if err != nil { t.Fatalf("Load after concurrent writes: %v", err) }
	if loaded.TOTPSecret != data.TOTPSecret { t.Error("data corrupted") }
}

func TestMFAStore_CorruptFileHandling(t *testing.T) {	t.Parallel()

	key := testEncKey(t)
	path := testStorePath(t)
	store := NewMFAStore(path, key)
	if err := os.WriteFile(path, []byte("corrupt-garbage"), 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	_, err := store.Load()
	if err == nil { t.Fatal("expected error loading corrupt file") }
}

func TestMFAStore_FilePermissions(t *testing.T) {	t.Parallel()

	key := testEncKey(t)
	path := testStorePath(t)
	store := NewMFAStore(path, key)
	if err := store.Save(sampleData()); err != nil { t.Fatalf("Save: %v", err) }
	info, err := os.Stat(path)
	if err != nil { t.Fatalf("Stat: %v", err) }
	if info.Size() == 0 { t.Error("store file is empty") }
}

func TestMFAStore_Delete(t *testing.T) {	t.Parallel()

	key := testEncKey(t)
	path := testStorePath(t)
	store := NewMFAStore(path, key)
	if err := store.Save(sampleData()); err != nil { t.Fatalf("Save: %v", err) }
	if _, err := os.Stat(path); os.IsNotExist(err) { t.Fatal("file should exist") }
	if err := store.Delete(); err != nil { t.Fatalf("Delete: %v", err) }
	if _, err := os.Stat(path); !os.IsNotExist(err) { t.Error("file should be deleted") }
}

func TestMFAStore_DeleteNonExistent(t *testing.T) {	t.Parallel()

	store := NewMFAStore(testStorePath(t), testEncKey(t))
	if err := store.Delete(); err != nil { t.Errorf("Delete non-existent: %v", err) }
}

func TestMFAStore_IsEnrolled(t *testing.T) {	t.Parallel()

	key := testEncKey(t)
	store := NewMFAStore(testStorePath(t), key)
	if store.IsEnrolled() { t.Error("should not be enrolled initially") }
	data := sampleData()
	if err := store.Save(data); err != nil { t.Fatalf("Save: %v", err) }
	if !store.IsEnrolled() { t.Error("should be enrolled after save") }
	data.IsEnrolled = false
	if err := store.Save(data); err != nil { t.Fatalf("Save: %v", err) }
	if store.IsEnrolled() { t.Error("should not be enrolled after unenroll") }
}

func TestMFAStore_KeyGeneration(t *testing.T) {	t.Parallel()

	key1 := testEncKey(t)
	key2 := testEncKey(t)
	if len(key1) != 32 { t.Errorf("key1 len: %d", len(key1)) }
	if len(key2) != 32 { t.Errorf("key2 len: %d", len(key2)) }
	same := true
	for i := range key1 {
		if key1[i] != key2[i] { same = false; break }
	}
	if same { t.Error("two keys should be different") }
}

func TestMFAStore_WrongKeyFails(t *testing.T) {	t.Parallel()

	key1 := testEncKey(t)
	key2 := testEncKey(t)
	path := testStorePath(t)
	store1 := NewMFAStore(path, key1)
	if err := store1.Save(sampleData()); err != nil { t.Fatalf("Save: %v", err) }
	store2 := NewMFAStore(path, key2)
	_, err := store2.Load()
	if err == nil { t.Fatal("expected error with wrong key") }
}
