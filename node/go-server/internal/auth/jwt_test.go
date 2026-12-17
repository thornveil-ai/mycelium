// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package auth

import (
	"crypto/rsa"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestJWTService(t *testing.T) *JWTService {
	t.Helper()
	svc, err := NewJWTService(JWTConfig{
		Issuer:          "rigrun",
		AccessTokenTTL:  15 * time.Minute,
		RefreshTokenTTL: 7 * 24 * time.Hour,
		KeyID:           "test-kid-01",
	})
	require.NoError(t, err)
	return svc
}

func TestGenerateAndVerifyAccessToken(t *testing.T) {	t.Parallel()

	svc := newTestJWTService(t)

	tokenString, err := svc.GenerateAccessToken(
		"user-123", "admin", []string{"read", "write", "admin"},
		"session-abc", true, "device-xyz",
	)
	require.NoError(t, err)
	assert.NotEmpty(t, tokenString)

	// Verify the token
	claims, err := svc.VerifyAccessToken(tokenString)
	require.NoError(t, err)

	assert.Equal(t, "user-123", claims.Subject)
	assert.Equal(t, "admin", claims.Role)
	assert.Equal(t, []string{"read", "write", "admin"}, claims.Perms)
	assert.Equal(t, "session-abc", claims.SessionID)
	assert.True(t, claims.MFA)
	assert.Equal(t, "device-xyz", claims.DeviceID)
	assert.Equal(t, "rigrun", claims.Issuer)
	assert.True(t, strings.HasPrefix(claims.ID, "tok_"))
}

func TestAccessTokenExpiry(t *testing.T) {	t.Parallel()

	// Create a service with a very short TTL
	svc, err := NewJWTService(JWTConfig{
		Issuer:         "rigrun",
		AccessTokenTTL: -1 * time.Second, // already expired
		KeyID:          "test-kid-exp",
	})
	require.NoError(t, err)

	tokenString, err := svc.GenerateAccessToken(
		"user-expired", "user", []string{"read"}, "", false, "",
	)
	require.NoError(t, err)

	// Verification should fail because the token is expired
	_, err = svc.VerifyAccessToken(tokenString)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "token is expired")
}

func TestInvalidSigningMethod(t *testing.T) {	t.Parallel()

	svc := newTestJWTService(t)

	// Create a token signed with HMAC instead of RSA
	hmacToken := jwt.NewWithClaims(jwt.SigningMethodHS256, &RigRunClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   "user-hmac",
			Issuer:    "rigrun",
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(15 * time.Minute)),
			IssuedAt:  jwt.NewNumericDate(time.Now()),
		},
		Role: "user",
	})

	// Sign with a random secret (HMAC)
	hmacSigned, err := hmacToken.SignedString([]byte("my-secret-key"))
	require.NoError(t, err)

	// Verification should reject the HMAC-signed token
	_, err = svc.VerifyAccessToken(hmacSigned)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "signing method")
}

func TestInvalidIssuer(t *testing.T) {	t.Parallel()

	// Create a service with issuer "rigrun"
	svc := newTestJWTService(t)

	// Create a token with a different issuer, signed with the same key
	svc.mu.RLock()
	privKey := svc.privateKey
	kid := svc.config.KeyID
	svc.mu.RUnlock()

	wrongIssuerClaims := &RigRunClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   "user-wrong-issuer",
			Issuer:    "not-rigrun",
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(15 * time.Minute)),
			IssuedAt:  jwt.NewNumericDate(time.Now()),
		},
		Role: "user",
	}

	token := jwt.NewWithClaims(jwt.SigningMethodRS256, wrongIssuerClaims)
	token.Header["kid"] = kid

	signed, err := token.SignedString(privKey)
	require.NoError(t, err)

	// Verification should fail due to wrong issuer
	_, err = svc.VerifyAccessToken(signed)
	assert.Error(t, err)
}

func TestRefreshTokenGeneration(t *testing.T) {	t.Parallel()

	token, err := GenerateRefreshToken()
	require.NoError(t, err)

	// Check prefix
	assert.True(t, strings.HasPrefix(token, "rrt_"), "refresh token should have rrt_ prefix")

	// Check total length: "rrt_" (4) + 64 hex chars = 68
	assert.Equal(t, 68, len(token), "refresh token should be 68 characters (4 prefix + 64 hex)")
}

func TestJWKSFormat(t *testing.T) {	t.Parallel()

	svc := newTestJWTService(t)

	jwksData, err := svc.GetJWKS()
	require.NoError(t, err)

	// Parse the JSON
	var jwks map[string]interface{}
	err = json.Unmarshal(jwksData, &jwks)
	require.NoError(t, err)

	// Check top-level structure
	keys, ok := jwks["keys"].([]interface{})
	require.True(t, ok, "JWKS must have a 'keys' array")
	require.Len(t, keys, 1, "JWKS should have exactly 1 key")

	// Check key fields
	key, ok := keys[0].(map[string]interface{})
	require.True(t, ok)

	assert.Equal(t, "RSA", key["kty"])
	assert.Equal(t, "sig", key["use"])
	assert.Equal(t, "RS256", key["alg"])
	assert.Equal(t, "test-kid-01", key["kid"])
	assert.NotEmpty(t, key["n"])
	assert.NotEmpty(t, key["e"])
}

func TestTokenIDUniqueness(t *testing.T) {	t.Parallel()

	ids := make(map[string]bool, 1000)

	for i := 0; i < 1000; i++ {
		id, err := generateTokenID()
		assert.NoError(t, err, "generateTokenID should not fail")
		assert.True(t, strings.HasPrefix(id, "tok_"), "token ID should have tok_ prefix")
		assert.False(t, ids[id], "token ID collision at iteration %d: %s", i, id)
		ids[id] = true
	}

	assert.Equal(t, 1000, len(ids), "all 1000 token IDs should be unique")
}

func TestKeyRotation(t *testing.T) {	t.Parallel()

	// Create a JWTService and a KeyManager
	svc := newTestJWTService(t)
	km := NewKeyManager(svc)

	// Sign a token with the current (original) key
	tokenString, err := svc.GenerateAccessToken(
		"user-rotation", "user", []string{"read"}, "", false, "",
	)
	require.NoError(t, err)

	// Verify it works with the current key
	claims, err := svc.VerifyAccessToken(tokenString)
	require.NoError(t, err)
	assert.Equal(t, "user-rotation", claims.Subject)

	// Rotate the key
	err = km.RotateKey()
	require.NoError(t, err)

	// Get verification keys (should include both current and previous)
	verifyKeys := km.GetVerificationKeys()
	assert.Len(t, verifyKeys, 2, "should have both current and previous keys after rotation")

	// The old token should still verify against the previous key
	verifiedWithOld := false
	for _, pubKey := range verifyKeys {
		_, err := verifyWithKey(tokenString, pubKey)
		if err == nil {
			verifiedWithOld = true
			break
		}
	}
	assert.True(t, verifiedWithOld, "token signed with old key should verify during overlap period")

	// Update the JWTService with the new key
	newPriv, newKID := km.GetSigningKey()
	svc.SetKeys(newPriv, newKID)

	// Sign a new token with the rotated key
	newTokenString, err := svc.GenerateAccessToken(
		"user-after-rotation", "user", []string{"read"}, "", false, "",
	)
	require.NoError(t, err)

	// Verify new token works
	newClaims, err := svc.VerifyAccessToken(newTokenString)
	require.NoError(t, err)
	assert.Equal(t, "user-after-rotation", newClaims.Subject)

	// Old token should NOT verify with the new key alone
	_, err = svc.VerifyAccessToken(tokenString)
	assert.Error(t, err, "old token should not verify with only the new key")

	// But should verify using VerifyAccessTokenWithKeys with both keys
	oldClaims, err := svc.VerifyAccessTokenWithKeys(tokenString, verifyKeys)
	require.NoError(t, err)
	assert.Equal(t, "user-rotation", oldClaims.Subject)

	// Test JWKS contains both keys
	jwksData, err := km.GetJWKSet()
	require.NoError(t, err)

	var jwks map[string]interface{}
	err = json.Unmarshal(jwksData, &jwks)
	require.NoError(t, err)

	keys := jwks["keys"].([]interface{})
	assert.Len(t, keys, 2, "JWKS should contain both current and previous keys")
}

// verifyWithKey verifies a JWT token with a specific public key.
func verifyWithKey(tokenString string, pubKey *rsa.PublicKey) (*RigRunClaims, error) {
	token, err := jwt.ParseWithClaims(tokenString, &RigRunClaims{}, func(token *jwt.Token) (interface{}, error) {
		return pubKey, nil
	})
	if err != nil {
		return nil, err
	}

	claims, ok := token.Claims.(*RigRunClaims)
	if !ok || !token.Valid {
		return nil, jwt.ErrTokenMalformed
	}

	return claims, nil
}
