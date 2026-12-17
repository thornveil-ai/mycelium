// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

// Package mesh: config tamper detection.
//
// Adversary scenario: device captured powered-off, adversary mounts
// disk + edits node-config.yaml or peers.yaml to redirect mesh
// traffic, change classification ceiling, or insert a malicious peer.
// On power-on, Mycelium starts and unknowingly serves the adversary's
// modified config.
//
// Tamper detection: at first start (or after legitimate config
// change), Mycelium computes HMAC-SHA256 over node-config.yaml +
// peers.yaml + mesh-secret keyed by the mesh secret itself. The HMAC
// is stored in <config_dir>/.config-hmac. On every subsequent start,
// the HMAC is recomputed and compared. Mismatch = refuse to start
// unless --force.
//
// Why HMAC vs signature: the mesh secret is already the trust anchor
// for invite tokens; adding a separate signing key would multiply the
// rotation surface. HMAC keyed by the mesh secret means an adversary
// who can edit the config but does NOT have the secret cannot forge
// the matching HMAC. An adversary who DOES have the secret already
// owns the team mesh; tamper detection cannot help against that.
package mesh

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// TamperHMACFilename is the per-config-dir file that stores the
// expected HMAC. Mode 0400, owned by the mycelium user.
const TamperHMACFilename = ".config-hmac"

var (
	// ErrTamperMismatch is returned by VerifyConfigHMAC when the
	// stored HMAC does not match the computed one. Callers refuse
	// to start unless an admin --force flag is set.
	ErrTamperMismatch = errors.New("tamper: config HMAC mismatch (use --force to override)")

	// ErrTamperMissing is returned when no HMAC file exists yet.
	// First-run case: caller computes + writes a fresh HMAC.
	ErrTamperMissing = errors.New("tamper: no HMAC file (first run; will be created)")
)

// ComputeConfigHMAC reads each path in order, hashes the contents
// keyed by secret, and returns the hex digest. Missing paths are
// hashed as zero bytes so an adversary cannot mask tampering by
// deleting a file.
func ComputeConfigHMAC(secret []byte, paths ...string) (string, error) {
	if len(secret) < 32 {
		return "", fmt.Errorf("tamper: secret too short (%d bytes; require >=32)", len(secret))
	}
	mac := hmac.New(sha256.New, secret)
	for _, p := range paths {
		// Include the path string itself so reordering files in the
		// argument list invalidates the HMAC.
		mac.Write([]byte("path:" + p + "\n"))
		f, err := os.Open(p)
		if err != nil {
			if os.IsNotExist(err) {
				mac.Write([]byte("missing\n"))
				continue
			}
			return "", fmt.Errorf("tamper: open %s: %w", p, err)
		}
		if _, err := io.Copy(mac, f); err != nil {
			f.Close()
			return "", fmt.Errorf("tamper: read %s: %w", p, err)
		}
		f.Close()
		mac.Write([]byte("\n"))
	}
	return hex.EncodeToString(mac.Sum(nil)), nil
}

// WriteConfigHMAC computes the HMAC over paths and writes it to the
// HMAC file under configDir. Mode 0400. Used by the wizard + the CLI
// after legitimate config changes.
func WriteConfigHMAC(configDir string, secret []byte, paths ...string) error {
	digest, err := ComputeConfigHMAC(secret, paths...)
	if err != nil {
		return err
	}
	hmacPath := filepath.Join(configDir, TamperHMACFilename)
	return os.WriteFile(hmacPath, []byte(digest), 0o400)
}

// ReadConfigHMAC returns the stored HMAC digest from the file. Returns
// ErrTamperMissing when the file does not exist.
func ReadConfigHMAC(configDir string) (string, error) {
	hmacPath := filepath.Join(configDir, TamperHMACFilename)
	data, err := os.ReadFile(hmacPath)
	if err != nil {
		if os.IsNotExist(err) {
			return "", ErrTamperMissing
		}
		return "", fmt.Errorf("tamper: read %s: %w", hmacPath, err)
	}
	return string(data), nil
}

// VerifyConfigHMAC computes the HMAC over paths and compares it to
// the stored digest under configDir. Returns ErrTamperMismatch on
// mismatch, ErrTamperMissing when no stored HMAC exists yet, nil on
// successful verification.
//
// Callers refuse to start on ErrTamperMismatch unless an admin
// --force flag is set; on ErrTamperMissing, callers compute + write a
// fresh HMAC (first-run behavior).
func VerifyConfigHMAC(configDir string, secret []byte, paths ...string) error {
	stored, err := ReadConfigHMAC(configDir)
	if err != nil {
		return err
	}
	got, err := ComputeConfigHMAC(secret, paths...)
	if err != nil {
		return err
	}
	if !hmac.Equal([]byte(stored), []byte(got)) {
		return ErrTamperMismatch
	}
	return nil
}
