// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package mesh: capture-resistant key handling.
//
// tactical SOF operators in the Indo-Pacific work behind or near contested
// lines. If their hardware is captured, every persistent artifact on
// disk that could authenticate them to the team mesh becomes a tool for
// the adversary. Zeroize is the answer: a single deliberate gesture that
// dissolves the device's place in the mesh and leaves nothing useful
// behind.
//
// Two complementary mechanisms:
//
//  1. Volatile keys: when MeshConfig.VolatileKeys=true, the TLS cert and
//     key are generated in-memory at start and NEVER written to disk.
//     Process exit = key gone. Survives only as long as the operator
//     wants it to.
//
//  2. Zeroize CLI: `mycelium-node zeroize` removes every on-disk
//     artifact (TLS cert/key, mesh secret, peer manifest, audit log,
//     pin store cache, node-config). Idempotent. Fast (operator hits it,
//     walks away). Single command.
//
// Threat model addressed: hardware capture with disk forensics.
// Threat model NOT addressed (v1.1+): live process memory dump while
// running. For that, the operator must pull power before capture or use
// hardware-backed key storage (TPM / HSM / PIV-as-keystore).
package mesh

import (
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
)

// ZeroizeOptions configures a Zeroize operation.
type ZeroizeOptions struct {
	// Paths is the explicit list of files to remove. Each is removed if
	// it exists; missing files are not errors (zeroize is idempotent).
	// Files are overwritten with random bytes BEFORE delete to defeat
	// disk-recovery on spinning media. SSDs with TRIM make the overwrite
	// best-effort; full hardware destruction remains the gold standard.
	Paths []string

	// Logger receives per-file outcome lines. Nil falls back to
	// slog.Default().
	Logger *slog.Logger

	// SkipOverwrite skips the random-byte overwrite pass. Default false
	// (overwrite enabled). Set true when paths are on a known-SSD volume
	// and overwrite is more harm than help (write amplification).
	SkipOverwrite bool
}

// ZeroizeResult is the structured outcome of a zeroize call.
type ZeroizeResult struct {
	Removed   []string // files successfully removed
	Missing   []string // files that did not exist (idempotent: not failures)
	Failed    map[string]error
	Overwrote []string // files that were overwritten before removal
}

// Zeroize removes every file in opts.Paths. It overwrites each with
// cryptographically random bytes (when not skipped) before unlinking, to
// defeat disk-recovery tools. Missing files are NOT errors. Permission
// errors and other failures are aggregated into Result.Failed but do not
// stop the loop; tactical SOF operators want zeroize to clear as much as
// possible even when one file is locked.
func Zeroize(opts ZeroizeOptions) *ZeroizeResult {
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	res := &ZeroizeResult{
		Failed: make(map[string]error),
	}
	for _, path := range opts.Paths {
		if path == "" {
			continue
		}
		info, err := os.Stat(path)
		if err != nil {
			if os.IsNotExist(err) {
				res.Missing = append(res.Missing, path)
				logger.Info("zeroize: missing", "path", path)
				continue
			}
			res.Failed[path] = err
			logger.Warn("zeroize: stat failed", "path", path, "err", err)
			continue
		}
		if info.IsDir() {
			res.Failed[path] = fmt.Errorf("path is a directory, refuse: %s", path)
			logger.Warn("zeroize: refuses to recurse into directory", "path", path)
			continue
		}

		if !opts.SkipOverwrite {
			if err := overwriteFile(path, info.Size()); err != nil {
				logger.Warn("zeroize: overwrite failed (proceeding to remove)",
					"path", path, "err", err)
			} else {
				res.Overwrote = append(res.Overwrote, path)
			}
		}

		if err := os.Remove(path); err != nil {
			res.Failed[path] = err
			logger.Warn("zeroize: remove failed", "path", path, "err", err)
			continue
		}
		res.Removed = append(res.Removed, path)
		logger.Info("zeroize: removed", "path", path)
	}
	return res
}

// overwriteFile writes random bytes over the entire length of path. The
// file is opened O_WRONLY (no truncate) so the on-disk extent is fully
// covered, then synced to flush page cache to media.
func overwriteFile(path string, size int64) error {
	if size <= 0 {
		return nil
	}
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer f.Close()

	const chunk = 64 * 1024
	buf := make([]byte, chunk)
	written := int64(0)
	for written < size {
		want := chunk
		if remaining := size - written; remaining < int64(chunk) {
			want = int(remaining)
		}
		if _, err := rand.Read(buf[:want]); err != nil {
			return err
		}
		n, err := f.Write(buf[:want])
		if err != nil {
			return err
		}
		written += int64(n)
	}
	return f.Sync()
}

// ============================================================================
// MESH-LEVEL ZEROIZE
// ============================================================================

// Zeroize wipes the in-memory secrets held by this Mesh and removes the
// on-disk artifacts identified by the provided paths. Call AFTER the
// process is no longer expected to function as a peer (typically from
// the `mycelium-node zeroize` CLI handler, not at runtime).
//
// In-memory wipe covers:
//   - InviteSigner shared HMAC secret (zeroed in place)
//   - PinStore (cleared)
//   - Registry (peers removed)
//
// On-disk wipe covers any files in opts.Paths (typically TLS cert+key,
// mesh secret, peer manifest, audit log, node-config).
//
// Returns the zeroize result. Errors on individual files are aggregated
// into the result's Failed map; this method does not return an error
// even if some files cannot be removed -- partial success beats no
// success in a capture scenario.
func (m *Mesh) Zeroize(opts ZeroizeOptions) *ZeroizeResult {
	if opts.Logger == nil {
		opts.Logger = m.logger.With("subsystem", "zeroize")
	}
	if m.invites != nil {
		m.invites.ZeroizeSecret()
	}
	if m.pins != nil {
		m.pins.ZeroizeAll()
	}
	if m.registry != nil {
		for _, p := range m.registry.List() {
			m.registry.Remove(p.NodeID)
		}
	}
	return Zeroize(opts)
}

// ============================================================================
// IN-MEMORY WIPES
// ============================================================================

// ZeroizeSecret wipes the InviteSigner's shared HMAC secret in place and
// disables further token operations. Subsequent Mint/Verify calls return
// ErrInviteSecretMissing. Safe to call multiple times.
func (s *InviteSigner) ZeroizeSecret() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.secret {
		s.secret[i] = 0
	}
	s.secret = nil
	for jti := range s.seenJTI {
		delete(s.seenJTI, jti)
	}
}

// ZeroizeAll clears every pinned fingerprint. Safe to call multiple times.
func (p *PinStore) ZeroizeAll() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for k := range p.pins {
		delete(p.pins, k)
	}
}

// ============================================================================
// PATH HELPERS
// ============================================================================

// CommonZeroizePaths returns the standard set of on-disk paths to wipe
// when zeroizing a Mycelium node, given the config root directory.
// Operators rarely override this; the CLI handler defaults to it.
func CommonZeroizePaths(configDir string) []string {
	if configDir == "" {
		return nil
	}
	return []string{
		filepath.Join(configDir, "node-config.yaml"),
		filepath.Join(configDir, "tls", "cert.pem"),
		filepath.Join(configDir, "tls", "key.pem"),
		filepath.Join(configDir, "mesh-secret"),
		filepath.Join(configDir, "peers.yaml"),
		filepath.Join(configDir, "audit.log"),
		filepath.Join(configDir, "audit.log.hmac"),
		filepath.Join(configDir, "pins.json"),
	}
}

// EnsureSecretFromMemory loads a mesh secret from disk into memory and,
// when volatile=true, immediately zeroizes the disk copy. Used by
// tactical-mode startup so the secret survives only in process memory
// for the lifetime of the process.
//
// Returns the secret bytes (caller must keep them alive only as long as
// needed) and a boolean indicating whether a disk wipe occurred.
func EnsureSecretFromMemory(path string, volatile bool) ([]byte, bool, error) {
	if path == "" {
		return nil, false, errors.New("mesh/zeroize: secret path required")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false, fmt.Errorf("mesh/zeroize: read secret: %w", err)
	}
	if !volatile {
		return data, false, nil
	}
	// Volatile mode: the secret must not survive on disk past this read.
	res := Zeroize(ZeroizeOptions{Paths: []string{path}})
	wiped := len(res.Removed) > 0
	return data, wiped, nil
}
