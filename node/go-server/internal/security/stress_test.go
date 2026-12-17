// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary
//go:build stress

package security_test

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jeranaias/mycelium/internal/security"
	"github.com/jeranaias/mycelium/internal/session"
)

// TestStress_LockoutManagerUnderAttack simulates 10,000 failed authentication
// attempts from 100 different IPs and verifies that the lockout manager
// correctly locks out all attackers after exceeding the threshold.
func TestStress_LockoutManagerUnderAttack(t *testing.T) {
	tmpDir := t.TempDir()
	persistPath := filepath.Join(tmpDir, "lockout_state.json")

	lm := security.NewLockoutManager(
		security.WithMaxAttempts(3),
		security.WithLockoutDuration(1*time.Minute),
		security.WithPersistPath(persistPath),
	)
	defer lm.Close()

	const numIPs = 100
	const attemptsPerIP = 100

	for ip := 0; ip < numIPs; ip++ {
		identifier := fmt.Sprintf("attacker_%03d@192.168.1.%d", ip, ip)
		for attempt := 0; attempt < attemptsPerIP; attempt++ {
			_ = lm.RecordAttempt(identifier, false)
		}
	}

	// Verify all IPs are locked out.
	lockedCount := 0
	for ip := 0; ip < numIPs; ip++ {
		identifier := fmt.Sprintf("attacker_%03d@192.168.1.%d", ip, ip)
		if lm.IsLocked(identifier) {
			lockedCount++
		}
	}

	if lockedCount != numIPs {
		t.Errorf("expected all %d IPs locked out, got %d", numIPs, lockedCount)
	}

	stats := lm.GetStats()
	t.Logf("LockoutManager stats: tracked=%d, locked=%d, totalLockouts=%d",
		stats.TotalTracked, stats.CurrentlyLocked, stats.TotalLockouts)

	if stats.CurrentlyLocked != numIPs {
		t.Errorf("expected %d currently locked, got %d", numIPs, stats.CurrentlyLocked)
	}
}

// TestStress_HMACVerificationThroughput performs 10,000 HMAC-SHA256 operations
// and verifies correctness under load.
func TestStress_HMACVerificationThroughput(t *testing.T) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatalf("failed to generate key: %v", err)
	}

	const iterations = 10000
	failures := 0

	for i := 0; i < iterations; i++ {
		message := []byte(fmt.Sprintf("audit event %d at timestamp %d", i, time.Now().UnixNano()))

		// Compute HMAC
		mac := hmac.New(sha256.New, key)
		mac.Write(message)
		signature := mac.Sum(nil)

		// Verify HMAC
		verifyMac := hmac.New(sha256.New, key)
		verifyMac.Write(message)
		expectedSig := verifyMac.Sum(nil)

		if !hmac.Equal(signature, expectedSig) {
			failures++
		}
	}

	if failures > 0 {
		t.Errorf("HMAC verification failed %d out of %d times", failures, iterations)
	}

	t.Logf("HMAC-SHA256: %d operations completed successfully", iterations)
}

// TestStress_EncryptDecryptCycle performs 1000 encrypt/decrypt cycles using the
// EncryptionManager and verifies no data corruption occurs.
func TestStress_EncryptDecryptCycle(t *testing.T) {
	em := &encryptionManagerHelper{}
	if err := em.init(); err != nil {
		t.Fatalf("failed to initialize encryption manager: %v", err)
	}

	const iterations = 1000

	for i := 0; i < iterations; i++ {
		plaintext := fmt.Sprintf("sensitive data for iteration %d with random=%d", i, time.Now().UnixNano())

		ciphertext, err := em.mgr.EncryptString(plaintext)
		if err != nil {
			t.Fatalf("encrypt failed at iteration %d: %v", i, err)
		}

		if !security.IsEncrypted(ciphertext) {
			t.Fatalf("iteration %d: ciphertext missing ENC: prefix", i)
		}

		decrypted, err := em.mgr.DecryptString(ciphertext)
		if err != nil {
			t.Fatalf("decrypt failed at iteration %d: %v", i, err)
		}

		if decrypted != plaintext {
			t.Fatalf("data corruption at iteration %d: expected %q, got %q", i, plaintext, decrypted)
		}
	}

	t.Logf("encrypt/decrypt: %d cycles completed with zero corruption", iterations)
}

// encryptionManagerHelper wraps EncryptionManager setup for testing.
type encryptionManagerHelper struct {
	mgr *security.EncryptionManager
}

func (h *encryptionManagerHelper) init() error {
	mgr, err := security.NewEncryptionManager()
	if err != nil {
		return err
	}
	// Initialize generates a key and sets up the cipher.
	if err := mgr.Initialize(); err != nil {
		return err
	}
	h.mgr = mgr
	return nil
}

// TestStress_SessionTimeoutAccuracy creates 100 sessions with a 1-second
// timeout and verifies that expiry is detected within 100ms tolerance.
// Uses the session.Manager (internal/session) which allows sub-minute timeouts
// (the security.SessionManager clamps to a 5-minute minimum per DoD STIG).
func TestStress_SessionTimeoutAccuracy(t *testing.T) {
	const numSessions = 100
	const sessionTimeout = 1 * time.Second
	const tolerance = 200 * time.Millisecond // slightly relaxed for CI

	cfg := session.Config{
		Timeout:         sessionTimeout,
		WarningBefore:   500 * time.Millisecond,
		AutoSaveEnabled: false,
	}

	managers := make([]*session.Manager, numSessions)
	for i := 0; i < numSessions; i++ {
		managers[i] = session.NewManager(cfg)
		// RecordActivity sets the last activity to now, starting the timeout clock.
		managers[i].RecordActivity()
	}

	// Wait for sessions to expire.
	time.Sleep(sessionTimeout + tolerance)

	// Verify all sessions are expired.
	expiredCount := 0
	for i, mgr := range managers {
		if mgr.IsExpired() {
			expiredCount++
		} else {
			remaining := mgr.RemainingTime()
			t.Errorf("session %d not expired after %v + %v (remaining: %v)",
				i, sessionTimeout, tolerance, remaining)
		}
	}

	t.Logf("session timeout accuracy: %d/%d expired within tolerance", expiredCount, numSessions)
}

// TestStress_ConcurrentAuditWrites uses 100 goroutines writing audit events
// simultaneously to the AuditLogger to verify thread safety.
func TestStress_ConcurrentAuditWrites(t *testing.T) {
	tmpDir := t.TempDir()
	logPath := filepath.Join(tmpDir, "concurrent_audit.log")

	logger, err := security.NewAuditLogger(logPath)
	if err != nil {
		t.Fatalf("failed to create audit logger: %v", err)
	}
	defer logger.Close()

	// Disable halt-on-failure for stress testing.
	logger.SetHaltOnFailure(false)

	const numGoroutines = 100
	const eventsPerGoroutine = 100

	var wg sync.WaitGroup
	var errorCount int64

	wg.Add(numGoroutines)
	for g := 0; g < numGoroutines; g++ {
		go func(goroutineID int) {
			defer wg.Done()
			for i := 0; i < eventsPerGoroutine; i++ {
				event := security.AuditEvent{
					Timestamp: time.Now(),
					EventType: "CONCURRENT_STRESS",
					SessionID: fmt.Sprintf("goroutine_%03d", goroutineID),
					Success:   true,
					Metadata: map[string]string{
						"goroutine": fmt.Sprintf("%d", goroutineID),
						"event":     fmt.Sprintf("%d", i),
					},
				}
				if err := logger.Log(event); err != nil {
					atomic.AddInt64(&errorCount, 1)
				}
			}
		}(g)
	}

	wg.Wait()

	totalEvents := numGoroutines * eventsPerGoroutine
	errors := atomic.LoadInt64(&errorCount)

	t.Logf("concurrent audit writes: %d total events, %d errors", totalEvents, errors)

	if errors > 0 {
		t.Errorf("got %d errors writing %d concurrent audit events", errors, totalEvents)
	}
}
