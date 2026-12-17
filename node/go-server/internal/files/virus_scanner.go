// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package files

import (
	"encoding/binary"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"strings"
	"time"
)

// =============================================================================
// VIRUS SCANNER INTERFACE
// =============================================================================

// VirusScanner defines the interface for scanning uploaded files for malware.
type VirusScanner interface {
	// Scan checks a file at the given path for viruses/malware.
	// Returns true if the file is infected, along with any error.
	Scan(filePath string) (infected bool, err error)
}

// =============================================================================
// NO-OP SCANNER
// =============================================================================

// NoOpScanner is a scanner that always reports files as clean.
// Used as a default when no virus scanning is configured.
type NoOpScanner struct{}

// Scan always returns not infected with no error.
func (s *NoOpScanner) Scan(filePath string) (bool, error) {
	return false, nil
}

// =============================================================================
// CLAMAV SCANNER
// =============================================================================

const (
	clamavDefaultSocket    = "/var/run/clamav/clamd.ctl"
	clamavConnectTimeout   = 5 * time.Second
	clamavScanTimeout      = 30 * time.Second
	clamavMaxChunkSize     = 2048
	clamavMaxStreamSize    = 25 * 1024 * 1024 // 25 MB
)

// ClamAVScanner scans files using ClamAV via the clamd INSTREAM protocol.
type ClamAVScanner struct {
	// SocketPath is the path to the clamd Unix socket.
	// Default: /var/run/clamav/clamd.ctl
	SocketPath string

	// TCPAddr is the TCP address for clamd (e.g., "localhost:3310").
	// Used when SocketPath is empty.
	TCPAddr string
}

// NewClamAVScanner creates a new ClamAV scanner.
func NewClamAVScanner(socketPath string) *ClamAVScanner {
	if socketPath == "" {
		socketPath = clamavDefaultSocket
	}
	return &ClamAVScanner{
		SocketPath: socketPath,
	}
}

// NewClamAVScannerTCP creates a ClamAV scanner that connects via TCP.
func NewClamAVScannerTCP(addr string) *ClamAVScanner {
	return &ClamAVScanner{
		TCPAddr: addr,
	}
}

// connect dials clamd over Unix socket or TCP with a connect timeout.
func (s *ClamAVScanner) connect() (net.Conn, error) {
	if s.TCPAddr != "" {
		return net.DialTimeout("tcp", s.TCPAddr, clamavConnectTimeout)
	}
	return net.DialTimeout("unix", s.SocketPath, clamavConnectTimeout)
}

// Scan checks a file using ClamAV's INSTREAM protocol.
// If clamd is unavailable, it logs a warning and returns clean (graceful degradation).
func (s *ClamAVScanner) Scan(filePath string) (bool, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return false, fmt.Errorf("open file for scan: %w", err)
	}
	defer f.Close()

	// Check file size before streaming.
	info, err := f.Stat()
	if err != nil {
		return false, fmt.Errorf("stat file for scan: %w", err)
	}
	if info.Size() > clamavMaxStreamSize {
		return false, fmt.Errorf("file too large for virus scan: %d bytes (max %d)", info.Size(), clamavMaxStreamSize)
	}

	conn, err := s.connect()
	if err != nil {
		log.Printf("CLAMAV_UNAVAILABLE | err=%v (degrading gracefully, treating as clean)", err)
		return false, nil
	}
	defer conn.Close()

	// Set overall scan deadline.
	if err := conn.SetDeadline(time.Now().Add(clamavScanTimeout)); err != nil {
		return false, fmt.Errorf("set scan deadline: %w", err)
	}

	// Send zINSTREAM command (null-terminated).
	if _, err := conn.Write([]byte("zINSTREAM\x00")); err != nil {
		return false, fmt.Errorf("send INSTREAM command: %w", err)
	}

	// Stream file data in length-prefixed chunks.
	buf := make([]byte, clamavMaxChunkSize)
	for {
		n, readErr := f.Read(buf)
		if n > 0 {
			// Write 4-byte big-endian chunk length followed by chunk data.
			var lenBuf [4]byte
			binary.BigEndian.PutUint32(lenBuf[:], uint32(n))
			if _, err := conn.Write(lenBuf[:]); err != nil {
				return false, fmt.Errorf("send chunk length: %w", err)
			}
			if _, err := conn.Write(buf[:n]); err != nil {
				return false, fmt.Errorf("send chunk data: %w", err)
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return false, fmt.Errorf("read file for scan: %w", readErr)
		}
	}

	// Send zero-length terminator chunk.
	var zeroBuf [4]byte
	if _, err := conn.Write(zeroBuf[:]); err != nil {
		return false, fmt.Errorf("send terminator: %w", err)
	}

	// Read the response from clamd.
	resp := make([]byte, 1024)
	n, err := conn.Read(resp)
	if err != nil && err != io.EOF {
		return false, fmt.Errorf("read clamd response: %w", err)
	}

	result := strings.TrimSpace(string(resp[:n]))

	// clamd responses:
	//   "stream: OK"         — file is clean
	//   "stream: <name> FOUND" — file is infected
	if strings.HasSuffix(result, "FOUND") {
		log.Printf("CLAMAV_INFECTED | file=%s result=%s", filePath, result)
		return true, nil
	}

	return false, nil
}
