// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package auth

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/hex"
	"fmt"
	"sync"
)

// keyEntry holds an RSA key pair and its associated key ID.
type keyEntry struct {
	PrivateKey *rsa.PrivateKey
	PublicKey  *rsa.PublicKey
	KeyID     string
}

// KeyManager manages RSA key rotation with overlap support.
// It holds the current signing key and optionally the previous key so that
// tokens signed with the old key remain verifiable during the rotation window.
type KeyManager struct {
	mu       sync.RWMutex
	current  *keyEntry
	previous *keyEntry
}

// NewKeyManager creates a KeyManager seeded with the given JWTService's key.
func NewKeyManager(svc *JWTService) *KeyManager {
	svc.mu.RLock()
	defer svc.mu.RUnlock()

	return &KeyManager{
		current: &keyEntry{
			PrivateKey: svc.privateKey,
			PublicKey:  svc.publicKey,
			KeyID:     svc.config.KeyID,
		},
	}
}

// RotateKey generates a new 2048-bit RSA key and moves the current key to previous.
// Tokens signed with the previous key will still verify during the overlap period.
func (km *KeyManager) RotateKey() error {
	privKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return fmt.Errorf("failed to generate new RSA key: %w", err)
	}

	kidBytes := make([]byte, 4)
	if _, err := rand.Read(kidBytes); err != nil {
		return fmt.Errorf("failed to generate key ID: %w", err)
	}
	kid := hex.EncodeToString(kidBytes)

	km.mu.Lock()
	defer km.mu.Unlock()

	km.previous = km.current
	km.current = &keyEntry{
		PrivateKey: privKey,
		PublicKey:  &privKey.PublicKey,
		KeyID:     kid,
	}

	return nil
}

// GetSigningKey returns the current (active) private key and its key ID for signing tokens.
func (km *KeyManager) GetSigningKey() (*rsa.PrivateKey, string) {
	km.mu.RLock()
	defer km.mu.RUnlock()
	return km.current.PrivateKey, km.current.KeyID
}

// GetVerificationKeys returns all active public keys for token verification.
// This includes the current key and the previous key (if present) to support
// tokens that were signed before rotation.
func (km *KeyManager) GetVerificationKeys() []*rsa.PublicKey {
	km.mu.RLock()
	defer km.mu.RUnlock()

	keys := []*rsa.PublicKey{km.current.PublicKey}
	if km.previous != nil {
		keys = append(keys, km.previous.PublicKey)
	}
	return keys
}

// GetJWKSet returns all active verification keys as a JWK Set JSON byte slice.
func (km *KeyManager) GetJWKSet() ([]byte, error) {
	km.mu.RLock()
	defer km.mu.RUnlock()

	keys := []*rsa.PublicKey{km.current.PublicKey}
	ids := []string{km.current.KeyID}

	if km.previous != nil {
		keys = append(keys, km.previous.PublicKey)
		ids = append(ids, km.previous.KeyID)
	}

	return buildJWKSJSON(keys, ids)
}
