// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package auth

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"os"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// JWTConfig holds configuration for the JWT service.
type JWTConfig struct {
	// PrivateKeyPath is the path to the RSA private key PEM file.
	// If empty, a key is generated in memory.
	// If set and the file does not exist, a key is generated and persisted with 0600 permissions.
	PrivateKeyPath string

	// Issuer is the JWT issuer claim value.
	Issuer string

	// AccessTokenTTL is the access token time-to-live.
	AccessTokenTTL time.Duration

	// RefreshTokenTTL is the refresh token time-to-live.
	RefreshTokenTTL time.Duration

	// KeyID is the key identifier used in the JWT header kid field.
	KeyID string
}

// RigRunClaims extends jwt.RegisteredClaims with custom authorization fields.
type RigRunClaims struct {
	jwt.RegisteredClaims

	// Role is the user's role (e.g. "admin", "user").
	Role string `json:"role"`

	// Perms is the list of permission scopes granted to the token.
	Perms []string `json:"perms,omitempty"`

	// SessionID is the session identifier for this token.
	SessionID string `json:"sid,omitempty"`

	// MFA indicates whether the user completed multi-factor authentication.
	MFA bool `json:"mfa"`

	// DeviceID is the device identifier that requested this token.
	DeviceID string `json:"device_id,omitempty"`
}

// TokenPair represents an access + refresh token pair returned from login/refresh endpoints.
type TokenPair struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	Scope        string `json:"scope,omitempty"`
}

// UserInfo is the public user information returned in auth responses.
type UserInfo struct {
	ID                  string `json:"id"`
	Username            string `json:"username"`
	Role                string `json:"role"`
	ClassificationLevel string `json:"classification_level"`
}

// LoginResponse is the full response for POST /api/v1/auth/login.
type LoginResponse struct {
	TokenPair
	User UserInfo `json:"user"`
}

// JWTService handles JWT token generation and validation using RS256.
type JWTService struct {
	privateKey *rsa.PrivateKey
	publicKey  *rsa.PublicKey
	config     JWTConfig
	mu         sync.RWMutex
}

// NewJWTService creates a new JWTService.
// If config.PrivateKeyPath is set and the file exists, the RSA key is loaded from it.
// Otherwise a 2048-bit RSA key is generated. If PrivateKeyPath is set, the generated
// key is persisted to that path with 0600 permissions.
func NewJWTService(config JWTConfig) (*JWTService, error) {
	// Apply defaults
	if config.Issuer == "" {
		config.Issuer = "rigrun"
	}
	if config.AccessTokenTTL == 0 {
		config.AccessTokenTTL = 15 * time.Minute
	}
	if config.RefreshTokenTTL == 0 {
		config.RefreshTokenTTL = 7 * 24 * time.Hour
	}
	if config.KeyID == "" {
		kidBytes := make([]byte, 4)
		if _, err := rand.Read(kidBytes); err != nil {
			return nil, fmt.Errorf("failed to generate key ID: %w", err)
		}
		config.KeyID = hex.EncodeToString(kidBytes)
	}

	var privateKey *rsa.PrivateKey

	// Attempt to load from PEM file
	if config.PrivateKeyPath != "" {
		pemData, err := os.ReadFile(config.PrivateKeyPath)
		if err == nil {
			block, _ := pem.Decode(pemData)
			if block == nil {
				return nil, fmt.Errorf("failed to decode PEM block from %s", config.PrivateKeyPath)
			}
			key, parseErr := x509.ParsePKCS1PrivateKey(block.Bytes)
			if parseErr != nil {
				// Try PKCS8
				pkcs8Key, pkcs8Err := x509.ParsePKCS8PrivateKey(block.Bytes)
				if pkcs8Err != nil {
					return nil, fmt.Errorf("failed to parse private key: PKCS1: %v, PKCS8: %v", parseErr, pkcs8Err)
				}
				var ok bool
				key, ok = pkcs8Key.(*rsa.PrivateKey)
				if !ok {
					return nil, fmt.Errorf("PKCS8 key is not RSA")
				}
			}
			privateKey = key
		} else if !os.IsNotExist(err) {
			return nil, fmt.Errorf("failed to read key file %s: %w", config.PrivateKeyPath, err)
		}
	}

	// Generate key if not loaded
	if privateKey == nil {
		var err error
		privateKey, err = rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			return nil, fmt.Errorf("failed to generate RSA key: %w", err)
		}

		// Persist if path configured
		if config.PrivateKeyPath != "" {
			keyBytes := x509.MarshalPKCS1PrivateKey(privateKey)
			pemBlock := &pem.Block{
				Type:  "RSA PRIVATE KEY",
				Bytes: keyBytes,
			}
			pemData := pem.EncodeToMemory(pemBlock)
			if err := os.WriteFile(config.PrivateKeyPath, pemData, 0600); err != nil {
				return nil, fmt.Errorf("failed to persist private key to %s: %w", config.PrivateKeyPath, err)
			}
		}
	}

	return &JWTService{
		privateKey: privateKey,
		publicKey:  &privateKey.PublicKey,
		config:     config,
	}, nil
}

// GenerateAccessToken creates a signed RS256 JWT access token.
func (s *JWTService) GenerateAccessToken(userID, role string, perms []string, sessionID string, mfa bool, deviceID string) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	now := time.Now()
	jti, err := generateTokenID()
	if err != nil {
		return "", err
	}

	claims := &RigRunClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   userID,
			Issuer:    s.config.Issuer,
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(s.config.AccessTokenTTL)),
			ID:        jti,
		},
		Role:      role,
		Perms:     perms,
		SessionID: sessionID,
		MFA:       mfa,
		DeviceID:  deviceID,
	}

	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	token.Header["kid"] = s.config.KeyID

	signed, err := token.SignedString(s.privateKey)
	if err != nil {
		return "", fmt.Errorf("failed to sign access token: %w", err)
	}

	return signed, nil
}

// VerifyAccessToken parses and validates a JWT access token.
// Returns the claims if the token is valid, or an error otherwise.
func (s *JWTService) VerifyAccessToken(tokenString string) (*RigRunClaims, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	token, err := jwt.ParseWithClaims(tokenString, &RigRunClaims{}, func(token *jwt.Token) (interface{}, error) {
		// Verify signing method is RSA
		if _, ok := token.Method.(*jwt.SigningMethodRSA); !ok {
			return nil, fmt.Errorf("unexpected signing method: %v", token.Header["alg"])
		}
		return s.publicKey, nil
	}, jwt.WithIssuer(s.config.Issuer))

	if err != nil {
		return nil, err
	}

	claims, ok := token.Claims.(*RigRunClaims)
	if !ok || !token.Valid {
		return nil, fmt.Errorf("invalid token claims")
	}

	return claims, nil
}

// VerifyAccessTokenWithKeys parses a JWT using multiple public keys for key rotation support.
func (s *JWTService) VerifyAccessTokenWithKeys(tokenString string, keys []*rsa.PublicKey) (*RigRunClaims, error) {
	s.mu.RLock()
	issuer := s.config.Issuer
	s.mu.RUnlock()

	var lastErr error
	for _, pubKey := range keys {
		token, err := jwt.ParseWithClaims(tokenString, &RigRunClaims{}, func(token *jwt.Token) (interface{}, error) {
			if _, ok := token.Method.(*jwt.SigningMethodRSA); !ok {
				return nil, fmt.Errorf("unexpected signing method: %v", token.Header["alg"])
			}
			return pubKey, nil
		}, jwt.WithIssuer(issuer))

		if err != nil {
			lastErr = err
			continue
		}

		claims, ok := token.Claims.(*RigRunClaims)
		if !ok || !token.Valid {
			lastErr = fmt.Errorf("invalid token claims")
			continue
		}

		return claims, nil
	}

	return nil, lastErr
}

// GenerateRefreshToken generates a 256-bit random opaque refresh token with rrt_ prefix.
func GenerateRefreshToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("failed to generate refresh token: %w", err)
	}
	return "rrt_" + hex.EncodeToString(b), nil
}

// GetJWKS returns the JWK Set JSON bytes containing the public RSA key.
func (s *JWTService) GetJWKS() ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return buildJWKSJSON([]*rsa.PublicKey{s.publicKey}, []string{s.config.KeyID})
}

// GetPublicKey returns the current public key.
func (s *JWTService) GetPublicKey() *rsa.PublicKey {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.publicKey
}

// GetKeyID returns the current key ID.
func (s *JWTService) GetKeyID() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.config.KeyID
}

// GetConfig returns a copy of the JWT configuration.
func (s *JWTService) GetConfig() JWTConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.config
}

// SetKeys replaces the signing key pair and key ID (used by KeyManager for rotation).
func (s *JWTService) SetKeys(privateKey *rsa.PrivateKey, keyID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.privateKey = privateKey
	s.publicKey = &privateKey.PublicKey
	s.config.KeyID = keyID
}

// buildJWKSJSON builds a JWK Set JSON from a list of public keys and key IDs.
func buildJWKSJSON(keys []*rsa.PublicKey, keyIDs []string) ([]byte, error) {
	jwks := make([]map[string]string, 0, len(keys))
	for i, pub := range keys {
		kid := ""
		if i < len(keyIDs) {
			kid = keyIDs[i]
		}

		n := pub.N
		e := big.NewInt(int64(pub.E))

		jwk := map[string]string{
			"kty": "RSA",
			"use": "sig",
			"alg": "RS256",
			"kid": kid,
			"n":   base64.RawURLEncoding.EncodeToString(n.Bytes()),
			"e":   base64.RawURLEncoding.EncodeToString(e.Bytes()),
		}
		jwks = append(jwks, jwk)
	}

	result := map[string]interface{}{
		"keys": jwks,
	}

	return json.Marshal(result)
}

// generateTokenID generates a unique token ID with tok_ prefix.
// Uses 16 random bytes encoded as hex. Returns an error if the CSPRNG fails
// rather than falling back to a predictable timestamp (NIST IA-5).
func generateTokenID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("failed to generate token ID: CSPRNG unavailable: %w", err)
	}
	return "tok_" + hex.EncodeToString(b), nil
}

// Sha256Hex returns the SHA-256 hash of the input as a hex string.
func Sha256Hex(input string) string {
	hash := sha256.Sum256([]byte(input))
	return hex.EncodeToString(hash[:])
}
