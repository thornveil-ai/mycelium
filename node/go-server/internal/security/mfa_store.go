// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// MFA Persistent Store - NIST 800-53 IA-2(1) compliance.
//
// Provides encrypted persistent storage for MFA secrets using AES-256-GCM.
// Stores data at ~/.rigrun/mfa_store.enc with a key file at ~/.rigrun/mfa.key.
package security

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/jeranaias/mycelium/internal/util"
)

// =============================================================================
// MFA STORE TYPES
// =============================================================================

// MFAStore provides encrypted persistent storage for MFA secrets.
// Stores data at ~/.rigrun/mfa_store.enc using AES-256-GCM encryption.
type MFAStore struct {
	storePath string
	encKey    []byte // 32-byte AES-256 key derived from key file
}

// MFAStoreData holds the persisted MFA enrollment data.
type MFAStoreData struct {
	TOTPSecret       string    `json:"totp_secret"`
	BackupCodeHashes []string  `json:"backup_code_hashes"` // SHA-256 hashed
	EnrolledAt       time.Time `json:"enrolled_at"`
	LastUsed         time.Time `json:"last_used"`
	IsEnrolled       bool      `json:"is_enrolled"`
}

// =============================================================================
// MFA STORE CONSTRUCTOR
// =============================================================================

// NewMFAStore creates a new MFAStore with the given store path and encryption key.
// The encKey must be exactly 32 bytes (AES-256).
func NewMFAStore(storePath string, encKey []byte) *MFAStore {
	return &MFAStore{
		storePath: storePath,
		encKey:    encKey,
	}
}

// DefaultMFAStore creates an MFAStore with default paths and auto-generated key.
// The key file is at ~/.rigrun/mfa.key and is generated on first use.
// The store file is at ~/.rigrun/mfa_store.enc.
func DefaultMFAStore() (*MFAStore, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("failed to get home directory: %w", err)
	}

	rigrunDir := filepath.Join(home, ".rigrun")
	if err := os.MkdirAll(rigrunDir, 0700); err != nil {
		return nil, fmt.Errorf("failed to create .rigrun directory: %w", err)
	}

	keyPath := filepath.Join(rigrunDir, "mfa.key")
	storePath := filepath.Join(rigrunDir, "mfa_store.enc")

	encKey, err := loadOrGenerateKeyFile(keyPath)
	if err != nil {
		return nil, fmt.Errorf("failed to load/generate MFA key: %w", err)
	}

	return NewMFAStore(storePath, encKey), nil
}

// =============================================================================
// MFA STORE METHODS
// =============================================================================

// Save encrypts and persists the MFAStoreData atomically.
// Format: [12-byte nonce][ciphertext + GCM tag]
func (s *MFAStore) Save(data *MFAStoreData) error {
	if data == nil {
		return fmt.Errorf("MFA store data cannot be nil")
	}

	// JSON encode the data
	plaintext, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("failed to marshal MFA data: %w", err)
	}

	// Encrypt with AES-256-GCM
	ciphertext, err := s.encrypt(plaintext)
	if err != nil {
		return fmt.Errorf("failed to encrypt MFA data: %w", err)
	}

	// Atomic write to prevent corruption
	dir := filepath.Dir(s.storePath)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("failed to create store directory: %w", err)
	}

	if err := util.AtomicWriteFileWithDir(s.storePath, ciphertext, 0600, 0700); err != nil {
		return fmt.Errorf("failed to write MFA store: %w", err)
	}

	return nil
}

// Load reads and decrypts the MFAStoreData from disk.
func (s *MFAStore) Load() (*MFAStoreData, error) {
	ciphertext, err := os.ReadFile(s.storePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("MFA store not found: not enrolled")
		}
		return nil, fmt.Errorf("failed to read MFA store: %w", err)
	}

	// Decrypt
	plaintext, err := s.decrypt(ciphertext)
	if err != nil {
		return nil, fmt.Errorf("failed to decrypt MFA store: %w", err)
	}

	// Unmarshal
	var data MFAStoreData
	if err := json.Unmarshal(plaintext, &data); err != nil {
		return nil, fmt.Errorf("failed to unmarshal MFA data: %w", err)
	}

	return &data, nil
}

// Delete securely removes the MFA store file.
func (s *MFAStore) Delete() error {
	// Overwrite with random data before removal (secure delete)
	info, err := os.Stat(s.storePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil // Already deleted
		}
		return fmt.Errorf("failed to stat MFA store: %w", err)
	}

	// Overwrite with random bytes
	randomData := make([]byte, info.Size())
	if _, err := io.ReadFull(rand.Reader, randomData); err == nil {
		// Best-effort overwrite; ignore errors
		_ = os.WriteFile(s.storePath, randomData, 0600)
	}

	// Remove the file
	if err := os.Remove(s.storePath); err != nil {
		return fmt.Errorf("failed to remove MFA store: %w", err)
	}

	return nil
}

// IsEnrolled performs a quick check to see if MFA enrollment data exists.
func (s *MFAStore) IsEnrolled() bool {
	data, err := s.Load()
	if err != nil {
		return false
	}
	return data.IsEnrolled
}

// =============================================================================
// ENCRYPTION HELPERS
// =============================================================================

// encrypt encrypts plaintext using AES-256-GCM.
// Returns: [12-byte nonce][ciphertext + GCM tag]
func (s *MFAStore) encrypt(plaintext []byte) ([]byte, error) {
	block, err := aes.NewCipher(s.encKey)
	if err != nil {
		return nil, fmt.Errorf("failed to create AES cipher: %w", err)
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("failed to create GCM: %w", err)
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("failed to generate nonce: %w", err)
	}

	// Seal appends ciphertext+tag to nonce
	ciphertext := gcm.Seal(nonce, nonce, plaintext, nil)
	return ciphertext, nil
}

// decrypt decrypts ciphertext encrypted with AES-256-GCM.
// Input format: [12-byte nonce][ciphertext + GCM tag]
func (s *MFAStore) decrypt(data []byte) ([]byte, error) {
	block, err := aes.NewCipher(s.encKey)
	if err != nil {
		return nil, fmt.Errorf("failed to create AES cipher: %w", err)
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("failed to create GCM: %w", err)
	}

	nonceSize := gcm.NonceSize()
	if len(data) < nonceSize {
		return nil, fmt.Errorf("ciphertext too short")
	}

	nonce, ciphertext := data[:nonceSize], data[nonceSize:]
	plaintext, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return nil, fmt.Errorf("decryption failed (wrong key or tampered data): %w", err)
	}

	return plaintext, nil
}

// =============================================================================
// KEY FILE MANAGEMENT
// =============================================================================

// loadOrGenerateKeyFile loads an existing key file or generates a new one.
// The key file contains 32 bytes of cryptographic randomness, used directly
// as the AES-256 encryption key.
// File permissions are set to 0600 (owner read/write only).
func loadOrGenerateKeyFile(keyPath string) ([]byte, error) {
	// Try to load existing key
	data, err := os.ReadFile(keyPath)
	if err == nil && len(data) == 32 {
		// Return a copy to avoid aliasing the read buffer
		key := make([]byte, 32)
		copy(key, data)
		return key, nil
	}

	// Generate new 32-byte key using crypto/rand
	key := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return nil, fmt.Errorf("failed to generate MFA key: %w", err)
	}

	// Ensure directory exists
	dir := filepath.Dir(keyPath)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("failed to create key directory: %w", err)
	}

	// Write key file with restrictive permissions
	if err := util.AtomicWriteFileWithDir(keyPath, key, 0600, 0700); err != nil {
		return nil, fmt.Errorf("failed to write MFA key file: %w", err)
	}

	return key, nil
}
