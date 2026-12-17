// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package tools

import (
	"net"
	"strings"
	"testing"
)

func TestWebFetchExecutor_EmptyURL(t *testing.T) {	t.Parallel()

	exec := &WebFetchExecutor{}
	result, _ := exec.Execute(nil, map[string]interface{}{"url": ""})
	if result.Success { t.Error("expected failure") }
}

func TestWebFetchExecutor_InvalidScheme(t *testing.T) {	t.Parallel()

	exec := &WebFetchExecutor{}
	_, err := exec.validateURL("ftp://example.com")
	if err == nil { t.Error("expected error for ftp") }
	if err != ErrInvalidScheme { t.Errorf("expected ErrInvalidScheme, got: %v", err) }
}

func TestWebFetchExecutor_ValidateURL_HTTPS(t *testing.T) {	t.Parallel()

	exec := &WebFetchExecutor{}
	u, err := exec.validateURL("https://example.com")
	if err != nil { t.Fatalf("error: %v", err) }
	if u.Scheme != "https" { t.Errorf("expected https, got %s", u.Scheme) }
}

func TestWebFetchExecutor_ValidateURL_UpgradesHTTP(t *testing.T) {	t.Parallel()

	exec := &WebFetchExecutor{}
	u, err := exec.validateURL("http://example.com")
	if err != nil { t.Fatalf("error: %v", err) }
	if u.Scheme != "https" { t.Error("HTTP should be upgraded to HTTPS") }
}

func TestWebFetchExecutor_BlocksLocalhost(t *testing.T) {	t.Parallel()

	exec := &WebFetchExecutor{}
	_, err := exec.validateURL("http://localhost/admin")
	if err == nil { t.Error("expected error for localhost") }
}

func TestWebFetchExecutor_BlocksMetadata(t *testing.T) {	t.Parallel()

	exec := &WebFetchExecutor{}
	_, err := exec.validateURL("http://169.254.169.254/latest/meta-data/")
	if err == nil { t.Error("expected error for metadata") }
}

func TestWebFetchExecutor_BlocksPrivateIP(t *testing.T) {	t.Parallel()

	exec := &WebFetchExecutor{}
	for _, u := range []string{"http://10.0.0.1/", "http://172.16.0.1/", "http://192.168.1.1/", "http://127.0.0.1/"} {
		_, err := exec.validateURL(u)
		if err == nil { t.Errorf("expected error for %s", u) }
	}
}

func TestWebFetchExecutor_IsBlockedIP(t *testing.T) {	t.Parallel()

	exec := &WebFetchExecutor{}
	for _, ip := range []string{"10.0.0.1", "172.16.0.1", "192.168.1.1", "127.0.0.1"} {
		if !exec.isBlockedIP(net.ParseIP(ip)) { t.Errorf("%s should be blocked", ip) }
	}
	for _, ip := range []string{"8.8.8.8", "1.1.1.1"} {
		if exec.isBlockedIP(net.ParseIP(ip)) { t.Errorf("%s should not be blocked", ip) }
	}
}

func TestHTMLToPlainText(t *testing.T) {	t.Parallel()

	exec := &WebFetchExecutor{}
	html := "<html><body><h1>Title</h1><p>Text</p><script>alert(1)</script></body></html>"
	result := exec.htmlToReadableText(html, false)
	if strings.Contains(result, "<") { t.Error("should strip tags") }
	if strings.Contains(result, "alert") { t.Error("should remove script") }
	if !strings.Contains(result, "Title") { t.Error("should have Title") }
}

func TestDecodeHTMLEntities(t *testing.T) {	t.Parallel()

	if got := decodeHTMLEntities("&amp;"); got != "&" { t.Errorf("got %q", got) }
	if got := decodeHTMLEntities("&lt;"); got != "<" { t.Errorf("got %q", got) }
	if got := decodeHTMLEntities("&gt;"); got != ">" { t.Errorf("got %q", got) }
}
