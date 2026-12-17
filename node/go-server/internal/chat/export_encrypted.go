// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package chat

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"

	"golang.org/x/crypto/pbkdf2"
)

// ============================================================================
// CONSTANTS
// ============================================================================

const (
	// encryptedVersionByte is the format version for encrypted exports.
	encryptedVersionByte byte = 0x01

	// pbkdf2Iterations is the number of PBKDF2 iterations for key derivation.
	pbkdf2Iterations = 100000

	// pbkdf2SaltLen is the length of the PBKDF2 salt in bytes.
	pbkdf2SaltLen = 32

	// aesKeyLen is the AES-256 key length in bytes.
	aesKeyLen = 32

	// gcmNonceLen is the GCM nonce length in bytes.
	gcmNonceLen = 12

	// encryptedHeaderLen is the total header length: version(1) + salt(32) + nonce(12).
	encryptedHeaderLen = 1 + pbkdf2SaltLen + gcmNonceLen
)

// ============================================================================
// ERRORS
// ============================================================================

var (
	// ErrEmptyPassphrase is returned when an empty passphrase is provided.
	ErrEmptyPassphrase = errors.New("passphrase must not be empty")

	// ErrDecryptionFailed is returned when decryption fails (wrong passphrase or corrupt data).
	ErrDecryptionFailed = errors.New("decryption failed: wrong passphrase or corrupted data")

	// ErrInvalidEncryptedFormat is returned when the encrypted data is too short or has wrong version.
	ErrInvalidEncryptedFormat = errors.New("invalid encrypted export format")
)

// ============================================================================
// EXPORT ENCRYPTED
// ============================================================================

// ExportEncrypted exports a conversation as JSON then encrypts it with AES-256-GCM
// using a PBKDF2-derived key from the passphrase.
//
// Output format: version_byte(1) || salt(32) || nonce(12) || ciphertext || tag
func ExportEncrypted(conv *Conversation, messages []*Message, passphrase string) ([]byte, error) {
	if passphrase == "" {
		return nil, ErrEmptyPassphrase
	}

	// Export as JSON first
	plaintext, err := ExportJSON(conv, messages)
	if err != nil {
		return nil, fmt.Errorf("export failed: %w", err)
	}

	// Generate random salt
	salt := make([]byte, pbkdf2SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return nil, fmt.Errorf("failed to generate salt: %w", err)
	}

	// Derive key with PBKDF2-SHA256
	key := pbkdf2.Key([]byte(passphrase), salt, pbkdf2Iterations, aesKeyLen, sha256.New)

	// Create AES-256-GCM cipher
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("failed to create cipher: %w", err)
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("failed to create GCM: %w", err)
	}

	// Generate random nonce
	nonce := make([]byte, gcmNonceLen)
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("failed to generate nonce: %w", err)
	}

	// Encrypt
	ciphertext := gcm.Seal(nil, nonce, plaintext, nil)

	// Assemble output: version || salt || nonce || ciphertext+tag
	output := make([]byte, 0, encryptedHeaderLen+len(ciphertext))
	output = append(output, encryptedVersionByte)
	output = append(output, salt...)
	output = append(output, nonce...)
	output = append(output, ciphertext...)

	return output, nil
}

// ============================================================================
// IMPORT ENCRYPTED
// ============================================================================

// ImportEncrypted decrypts an encrypted export and returns the conversation and messages.
func ImportEncrypted(data []byte, passphrase string) (*Conversation, []*Message, error) {
	if passphrase == "" {
		return nil, nil, ErrEmptyPassphrase
	}

	if len(data) < encryptedHeaderLen+1 {
		return nil, nil, ErrInvalidEncryptedFormat
	}

	// Parse header
	version := data[0]
	if version != encryptedVersionByte {
		return nil, nil, fmt.Errorf("%w: unsupported version %d", ErrInvalidEncryptedFormat, version)
	}

	salt := data[1 : 1+pbkdf2SaltLen]
	nonce := data[1+pbkdf2SaltLen : encryptedHeaderLen]
	ciphertext := data[encryptedHeaderLen:]

	// Derive key with PBKDF2-SHA256
	key := pbkdf2.Key([]byte(passphrase), salt, pbkdf2Iterations, aesKeyLen, sha256.New)

	// Create AES-256-GCM cipher
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to create cipher: %w", err)
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to create GCM: %w", err)
	}

	// Decrypt
	plaintext, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return nil, nil, ErrDecryptionFailed
	}

	// Import from JSON
	return ImportJSON(plaintext)
}
