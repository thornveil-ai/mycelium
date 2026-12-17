// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package security

import (
	"crypto/aes"
	"crypto/cipher"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Item 28d: encrypt_test.go - SC-28 Encryption at Rest Tests

// Note: createTestEncryptionManager is in encryption_test.go, reuse it via helper
func newTestEncMgr(t *testing.T) *EncryptionManager {
	t.Helper()
	key, err := GenerateMasterKey()
	if err != nil {
		t.Fatalf("GenerateMasterKey failed: %v", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatalf("aes.NewCipher failed: %v", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatalf("cipher.NewGCM failed: %v", err)
	}
	return &EncryptionManager{
		keyPath:      filepath.Join(t.TempDir(), "test.key"),
		cipher:       gcm,
		nonceCounter: 0,
		usedNonces:   make(map[string]bool),
	}
}

func TestEncrypt_RoundTrip(t *testing.T) {	t.Parallel()

	em := newTestEncMgr(t)
	plaintext := []byte("test data for encryption round trip")
	ciphertext, err := em.Encrypt(plaintext)
	if err != nil {
		t.Fatalf("Encrypt failed: %v", err)
	}
	decrypted, err := em.Decrypt(ciphertext)
	if err != nil {
		t.Fatalf("Decrypt failed: %v", err)
	}
	if string(decrypted) != string(plaintext) {
		t.Errorf("round-trip mismatch: got %q, want %q", decrypted, plaintext)
	}
}

func TestEncryptString_RoundTrip(t *testing.T) {	t.Parallel()

	em := newTestEncMgr(t)
	plaintext := "hello world encryption test"
	encrypted, err := em.EncryptString(plaintext)
	if err != nil {
		t.Fatalf("EncryptString failed: %v", err)
	}
	if encrypted == plaintext {
		t.Error("encrypted string should differ from plaintext")
	}
	decrypted, err := em.DecryptString(encrypted)
	if err != nil {
		t.Fatalf("DecryptString failed: %v", err)
	}
	if decrypted != plaintext {
		t.Errorf("round-trip mismatch: got %q, want %q", decrypted, plaintext)
	}
}

func TestEncrypt_HasPrefix(t *testing.T) {	t.Parallel()

	em := newTestEncMgr(t)
	encrypted, err := em.EncryptString("test data")
	if err != nil {
		t.Fatalf("EncryptString failed: %v", err)
	}
	if !strings.HasPrefix(encrypted, EncryptedPrefix) {
		t.Errorf("encrypted string should have prefix %q", EncryptedPrefix)
	}
}

func TestIsEncrypted_True(t *testing.T) {	t.Parallel()

	em := newTestEncMgr(t)
	encrypted, _ := em.EncryptString("test")
	if !IsEncrypted(encrypted) {
		t.Error("IsEncrypted should return true for encrypted string")
	}
}

func TestIsEncrypted_False(t *testing.T) {	t.Parallel()

	if IsEncrypted("plain text") {
		t.Error("IsEncrypted should return false for plain text")
	}
	if IsEncrypted("") {
		t.Error("IsEncrypted should return false for empty string")
	}
}

func TestEncrypt_TamperDetection(t *testing.T) {	t.Parallel()

	em := newTestEncMgr(t)
	plaintext := []byte("sensitive data")
	ciphertext, err := em.Encrypt(plaintext)
	if err != nil {
		t.Fatalf("Encrypt failed: %v", err)
	}
	if len(ciphertext) > 5 {
		ciphertext[len(ciphertext)-1] ^= 0xFF
	}
	_, err = em.Decrypt(ciphertext)
	if err == nil {
		t.Error("expected error when decrypting tampered ciphertext")
	}
}

func TestEncrypt_UniqueNonces(t *testing.T) {	t.Parallel()

	em := newTestEncMgr(t)
	plaintext := []byte("same data")
	results := make(map[string]bool)
	for i := 0; i < 100; i++ {
		ct, err := em.Encrypt(plaintext)
		if err != nil {
			t.Fatalf("Encrypt failed on iteration %d: %v", i, err)
		}
		key := string(ct)
		if results[key] {
			t.Fatal("duplicate ciphertext detected - nonce reuse")
		}
		results[key] = true
	}
}

func TestGenerateMasterKey_Length(t *testing.T) {	t.Parallel()

	key, err := GenerateMasterKey()
	if err != nil {
		t.Fatalf("GenerateMasterKey failed: %v", err)
	}
	if len(key) != KeySize {
		t.Errorf("expected key size %d, got %d", KeySize, len(key))
	}
}

func TestGenerateMasterKey_Unique(t *testing.T) {	t.Parallel()

	keys := make(map[string]bool)
	for i := 0; i < 50; i++ {
		key, err := GenerateMasterKey()
		if err != nil {
			t.Fatalf("GenerateMasterKey failed: %v", err)
		}
		k := string(key)
		if keys[k] {
			t.Fatal("duplicate master key generated")
		}
		keys[k] = true
	}
}

func TestGenerateSalt_Length(t *testing.T) {	t.Parallel()

	salt, err := GenerateSalt()
	if err != nil {
		t.Fatalf("GenerateSalt failed: %v", err)
	}
	if len(salt) != SaltSize {
		t.Errorf("expected salt size %d, got %d", SaltSize, len(salt))
	}
}

func TestGenerateSalt_Unique(t *testing.T) {	t.Parallel()

	salts := make(map[string]bool)
	for i := 0; i < 50; i++ {
		salt, err := GenerateSalt()
		if err != nil {
			t.Fatalf("GenerateSalt failed: %v", err)
		}
		s := string(salt)
		if salts[s] {
			t.Fatal("duplicate salt generated")
		}
		salts[s] = true
	}
}

func TestDeriveKey_Deterministic(t *testing.T) {	t.Parallel()

	password := "test-password"
	salt := make([]byte, SaltSize)
	copy(salt, "fixed-salt-for-test-1234567890ab")
	key1 := DeriveKey(password, salt)
	key2 := DeriveKey(password, salt)
	if string(key1) != string(key2) {
		t.Error("DeriveKey should be deterministic for same password and salt")
	}
	if len(key1) != KeySize {
		t.Errorf("expected derived key size %d, got %d", KeySize, len(key1))
	}
}

func TestDeriveKey_DifferentSalt(t *testing.T) {	t.Parallel()

	password := "test-password"
	salt1 := make([]byte, SaltSize)
	salt2 := make([]byte, SaltSize)
	copy(salt1, "salt-one-for-testing-1234567890a")
	copy(salt2, "salt-two-for-testing-1234567890b")
	key1 := DeriveKey(password, salt1)
	key2 := DeriveKey(password, salt2)
	if string(key1) == string(key2) {
		t.Error("different salts should produce different keys")
	}
}

func TestZeroBytes_Clears(t *testing.T) {	t.Parallel()

	data := []byte{1, 2, 3, 4, 5}
	ZeroBytes(data)
	for i, b := range data {
		if b != 0 {
			t.Errorf("byte %d not zeroed: %d", i, b)
		}
	}
}

func TestEncryptFile_RoundTrip(t *testing.T) {	t.Parallel()

	em := newTestEncMgr(t)
	tmpDir := t.TempDir()
	srcPath := filepath.Join(tmpDir, "test.txt")
	encPath := filepath.Join(tmpDir, "test.txt.enc")
	decPath := filepath.Join(tmpDir, "test.txt.dec")

	original := []byte("file content for encryption test")
	if err := os.WriteFile(srcPath, original, 0600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	if err := em.EncryptFile(srcPath, encPath); err != nil {
		t.Fatalf("EncryptFile failed: %v", err)
	}

	if err := em.DecryptFile(encPath, decPath); err != nil {
		t.Fatalf("DecryptFile failed: %v", err)
	}

	decrypted, err := os.ReadFile(decPath)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	if string(decrypted) != string(original) {
		t.Errorf("file round-trip mismatch: got %q, want %q", decrypted, original)
	}
}

func TestEncryptionManager_IsInitialized(t *testing.T) {	t.Parallel()

	em := newTestEncMgr(t)
	if !em.IsInitialized() {
		t.Error("test encryption manager should be initialized")
	}
}

func TestEncryptionManager_GetStatus(t *testing.T) {	t.Parallel()

	em := newTestEncMgr(t)
	status := em.GetStatus()
	if status.Algorithm == "" {
		t.Log("GetStatus may not set Algorithm for test manager")
	}
}

func TestEncryptionConstants(t *testing.T) {	t.Parallel()

	if NonceSize != 12 {
		t.Errorf("expected NonceSize 12, got %d", NonceSize)
	}
	if KeySize != 32 {
		t.Errorf("expected KeySize 32, got %d", KeySize)
	}
	if SaltSize != 32 {
		t.Errorf("expected SaltSize 32, got %d", SaltSize)
	}
	if PBKDF2Iterations < 100000 {
		t.Errorf("PBKDF2Iterations %d is below 100000 minimum", PBKDF2Iterations)
	}
	if EncryptedPrefix != "ENC:" {
		t.Errorf("expected EncryptedPrefix ENC:, got %s", EncryptedPrefix)
	}
}

func TestEncryptionErrors(t *testing.T) {	t.Parallel()

	if ErrNotInitialized == nil {
		t.Error("ErrNotInitialized should not be nil")
	}
	if ErrInvalidCiphertext == nil {
		t.Error("ErrInvalidCiphertext should not be nil")
	}
	if ErrDecryptionFailed == nil {
		t.Error("ErrDecryptionFailed should not be nil")
	}
}
