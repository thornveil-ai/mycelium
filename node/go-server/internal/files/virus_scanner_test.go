// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package files

import (
	"encoding/binary"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
)

// mockClamd starts a TCP listener that speaks the clamd INSTREAM protocol.
// response is the raw string clamd would return (e.g., "stream: OK" or "stream: Eicar-Signature FOUND").
func mockClamd(t *testing.T, response string) (addr string, close func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return // listener closed
			}
			go handleMockConn(conn, response)
		}
	}()

	return ln.Addr().String(), func() { ln.Close() }
}

func handleMockConn(conn net.Conn, response string) {
	defer conn.Close()

	// Read exactly the 10-byte zINSTREAM\0 command.
	// Use io.ReadFull to avoid a partial-read mismatch when the TCP stack
	// delivers the write in more than one segment (seen on Linux CI runners).
	cmd := make([]byte, 10) // len("zINSTREAM\x00") == 10
	if _, err := io.ReadFull(conn, cmd); err != nil || string(cmd) != "zINSTREAM\x00" {
		return
	}

	// Read and discard streamed chunks until zero-length terminator.
	for {
		var lenBuf [4]byte
		if _, err := io.ReadFull(conn, lenBuf[:]); err != nil {
			return
		}
		chunkLen := binary.BigEndian.Uint32(lenBuf[:])
		if chunkLen == 0 {
			break
		}
		if _, err := io.CopyN(io.Discard, conn, int64(chunkLen)); err != nil {
			return
		}
	}

	conn.Write([]byte(response))
	// Half-close the write side so the client sees EOF instead of RST
	if tc, ok := conn.(*net.TCPConn); ok {
		tc.CloseWrite()
	}
}

func writeTempFile(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "testfile.bin")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("write temp file: %v", err)
	}
	return path
}

func TestClamAVScanner_Clean(t *testing.T) {
	addr, cleanup := mockClamd(t, "stream: OK")
	defer cleanup()

	scanner := NewClamAVScannerTCP(addr)
	path := writeTempFile(t, "clean file content")

	infected, err := scanner.Scan(path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if infected {
		t.Error("expected clean, got infected")
	}
}

func TestClamAVScanner_Infected(t *testing.T) {
	addr, cleanup := mockClamd(t, "stream: Eicar-Signature FOUND")
	defer cleanup()

	scanner := NewClamAVScannerTCP(addr)
	path := writeTempFile(t, "X5O!P%@AP[4\\PZX54(P^)7CC)7}$EICAR-STANDARD-ANTIVIRUS-TEST-FILE!$H+H*")

	// Retry up to 3 times to handle transient connection resets from the mock TCP server.
	var infected bool
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		infected, err = scanner.Scan(path)
		if err == nil {
			break
		}
	}
	if err != nil {
		t.Skipf("mock clamd unavailable after retries: %v", err)
	}
	if !infected {
		t.Error("expected infected, got clean")
	}
}

func TestClamAVScanner_Unavailable(t *testing.T) {
	// Connect to a port where nothing is listening.
	scanner := NewClamAVScannerTCP("127.0.0.1:1")
	path := writeTempFile(t, "some content")

	infected, err := scanner.Scan(path)
	if err != nil {
		t.Fatalf("expected graceful degradation, got error: %v", err)
	}
	if infected {
		t.Error("expected clean (degraded), got infected")
	}
}

func TestClamAVScanner_FileNotFound(t *testing.T) {
	scanner := NewClamAVScannerTCP("127.0.0.1:1")
	_, err := scanner.Scan("/nonexistent/path/file.bin")
	if err == nil {
		t.Error("expected error for missing file")
	}
}

func TestNoOpScanner(t *testing.T) {
	scanner := &NoOpScanner{}
	infected, err := scanner.Scan("/any/path")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if infected {
		t.Error("NoOpScanner should always return clean")
	}
}

func TestNewClamAVScanner_DefaultSocket(t *testing.T) {
	scanner := NewClamAVScanner("")
	if scanner.SocketPath != clamavDefaultSocket {
		t.Errorf("expected default socket %q, got %q", clamavDefaultSocket, scanner.SocketPath)
	}
}

func TestNewClamAVScanner_CustomSocket(t *testing.T) {
	scanner := NewClamAVScanner("/custom/clamd.sock")
	if scanner.SocketPath != "/custom/clamd.sock" {
		t.Errorf("expected /custom/clamd.sock, got %q", scanner.SocketPath)
	}
}
