> **⚠️ AUDIT VINTAGE: PRE-v1.0.0** — This audit reflects the state of the
> `mesh` package BEFORE the v1.0.0 release work (commits `cd599fc` mTLS on
> worker channel, `7498cc2` HMAC-chained audit log, `03e83f7` mDNS auto-
> discovery via Zeroconf, `316236a` SPDX header + NOTICE sweep). Several
> findings below are at least partially closed by that work — peer auth is
> now mTLS-gated, audit chain is HMAC-tamper-evident, and the IP perimeter
> tightened. A re-audit against current `main` is the right next step; in
> the meantime, treat the table below as a historical risk register, not
> the current production posture. See `RELEASE-NOTES-v1.0.0.md` for the
> remediation work summary.

### Security Audit Report: P2P Mesh Forwarder (`mesh` package)

**Auditor:** Cybersecurity Researcher (Distributed AI Systems)
**Target:** `mesh` package (Go)
**Scope:** Injection, SSRF, DoS, Authentication, Data Exfiltration, Timing Channels.
**Severity:** **HIGH** (Critical vulnerabilities identified in SSRF and Resource Exhaustion).
**Vintage:** Pre-v1.0.0 — see banner above.

---

### 1. Critical Vulnerabilities

#### 1.1 Server-Side Request Forgery (SSRF) - **CRITICAL**
*   **Location:** `Forward` function, line: `peerURL := fmt.Sprintf("http://%s/v1/chat/completions", peer.Address)`
*   **Issue:** The `peer.Address` is directly interpolated into a URL string without validation.
    *   If `peer.Address` is derived from untrusted input (e.g., a node registration message, DNS record, or peer discovery protocol), an attacker can inject arbitrary URLs.
    *   **Attack Vectors:**
        *   **Internal Network Scanning:** `peer.Address` could be set to `127.0.0.1:8080`, `169.254.169.254` (Cloud metadata), or internal service IPs.
        *   **Protocol Bypass:** If the code allowed `https://` or `file://` (currently hardcoded to `http://`), it could bypass restrictions. Even with `http://`, an attacker can target internal HTTP services.
        *   **Redirects:** If the peer returns a 3xx redirect to an internal IP, the `http.Client` (unless configured otherwise) might follow it, though the initial request is the primary risk here.
*   **Impact:** Internal network reconnaissance, access to cloud metadata (AWS/Azure/GCP credentials), or interaction with internal admin panels.
*   **Remediation:**
    *   Validate `peer.Address` strictly (e.g., regex for IP:Port or allowlist of domains).
    *   Implement a custom `http.Transport` with `DialContext` that explicitly blocks private/internal IP ranges (RFC 1918, Loopback, Link-Local).
    *   Ensure `peer.Address` is never user-controlled.

#### 1.2 Denial of Service (DoS) - Resource Exhaustion
*   **Location:** `NewForwarder` and `Forward` function.
*   **Issue:**
    1.  **Unbounded Connection Time:** `Timeout: 0` is set on the `http.Client`. While `connectCtx` handles the *connection* phase, the `http.Client` itself has no timeout for the *entire* request lifecycle if the context passed to `Do` is not strictly enforced for the whole duration (though `connectCtx` is passed, the `Timeout` field on the client is redundant but confusing; the real issue is the lack of a total request timeout).
    2.  **Scanner Buffer:** `scanner.Buffer(make([]byte, 0, 64*1024), 256*1024)` sets a max buffer of 256KB. While reasonable, if an attacker sends a single massive SSE line (e.g., a 256KB+ token dump or a crafted "data:" line), it consumes memory.
    3.  **No Rate Limiting:** The `Forward` function does not check if the node is currently overloaded or if the peer is being abused.
*   **Impact:** An attacker can force the forwarder to hold open connections indefinitely or consume excessive memory/CPU by sending massive single-line events, leading to OOM (Out of Memory) or connection pool exhaustion.
*   **Remediation:**
    *   Set a reasonable `Timeout` on the `http.Client` (e.g., 5-10 minutes) to prevent hanging connections.
    *   Enforce a maximum line length for the `bufio.Scanner` or switch to a streaming parser that enforces chunk limits.
    *   Implement rate limiting at the mesh layer before calling `Forward`.

#### 1.3 Authentication & Authorization Gaps
*   **Location:** `Forward` function.
*   **Issue:**
    *   **No Peer Authentication:** The code assumes that if a `Peer` object exists, it is trusted. There is no verification of the peer's identity (e.g., mTLS, signed JWT, or shared secret) before forwarding the request.
    *   **Header Spoofing:** The header `X-Mycelium-Forwarded-By` is set using `peer.NodeID`. If `peer.NodeID` is not cryptographically verified, an attacker can spoof the identity of a trusted node.
    *   **No Request Validation:** The `ChatCompletionRequest` is marshaled and sent as-is. There is no validation of `Model`, `Temperature`, or `MaxTokens` against a policy (e.g., preventing a user from requesting a model the peer doesn't support or a `MaxTokens` that causes a crash).
*   **Impact:** Man-in-the-Middle (MitM) attacks, identity spoofing, and unauthorized access to peer resources.
*   **Remediation:**
    *   Implement mutual TLS (mTLS) or signed tokens for peer-to-peer communication.
    *   Validate `peer.NodeID` against a trusted registry before constructing the request.
    *   Sanitize `ChatCompletionRequest` fields (e.g., cap `MaxTokens`, validate `Model` name).

---

### 2. Medium Severity Issues

#### 2.1 Data Exfiltration & Privacy Leaks
*   **Location:** `Forward` and `ForwardCurrentTurn`.
*   **Issue:**
    *   **Context Leakage:** While the code attempts to send only the "current turn," it explicitly includes the `system` message if present (`if messages[0].Role == "system"`). If the system prompt contains sensitive instructions, API keys, or PII, this is exfiltrated to the peer.
    *   **Logging Sensitive Data:** The logger outputs `url`, `messages` (count), and `body` (error body). If the error body contains the user's prompt (which is possible if the peer echoes it back in an error), sensitive data is logged to disk or stdout.
    *   **Header Leakage:** `X-Mycelium-Forwarded-By` leaks the internal NodeID to the peer.
*   **Impact:** Leakage of system prompts, potential PII, and internal topology information.
*   **Remediation:**
    *   Strip `system` messages unless explicitly required and verified as safe.
    *   Sanitize log output to remove `body` content or redact sensitive fields.
    *   Avoid leaking internal NodeIDs in headers unless necessary for routing.

#### 2.2 Timing Channels (Side-Channel)
*   **Location:** `Forward` function.
*   **Issue:**
    *   `LatencyMs` is calculated and returned. While intended for reputation, if this data is exposed to an untrusted user or logged without sanitization, it can be used to infer network topology or the load on specific nodes.
    *   **Error Timing:** The time taken to fail (e.g., connection refused vs. timeout) can leak information about the reachability of internal services if the `peer.Address` is user-controlled (SSRF vector).
*   **Impact:** Network mapping and inference of internal service status.
*   **Remediation:**
    *   Do not expose raw latency metrics to untrusted clients.
    *   Normalize error responses to prevent timing-based inference.

#### 2.3 Input Validation (Injection Risk)
*   **Location:** `ForwardCurrentTurn` and `Forward`.
*   **Issue:**
    *   The `Content` field in `ChatMessage` is passed directly to JSON marshaling. While Go's `json` package handles escaping, if the downstream peer (the target AI) has a vulnerability in its prompt parsing (e.g., prompt injection), this forwarder acts as a conduit.
    *   **SSRF via Model Name:** If the `Model` field is used by the peer to construct internal paths (unlikely but possible in poorly written backends), it could be an injection vector.
*   **Impact:** Prompt injection attacks propagated to the mesh.
*   **Remediation:**
    *   Implement content filtering or sanitization before forwarding.
    *   Validate `Model` strings against a strict allowlist.

---

### 3. Code-Specific Recommendations

#### Fix 1: SSRF Mitigation (Custom Transport)
Replace the default `http.Transport` with one that blocks private IPs.

```go
import (
    "net"
    "net/http"
    "time"
)

func createSafeTransport() *http.Transport {
    dialer := &net.Dialer{
        Timeout:   30 * time.Second,
        KeepAlive: 30 * time.Second,
    }

    return &http.Transport{
        DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
            // Resolve the host
            host, _, err := net.SplitHostPort(addr)
            if err != nil {
                return nil, err
            }

            // Resolve IP
            ips, err := net.LookupIP(host)
            if err != nil {
                return nil, err
            }

            // Check all resolved IPs
            for _, ip := range ips {
                if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
                    return nil, fmt.Errorf("blocked: private or loopback IP %s", ip.String())
                }
            }

            return dialer.DialContext(ctx, network, addr)
        },
        MaxIdleConnsPerHost: 4,
        IdleConnTimeout:     90 * time.Second,
    }
}
```

#### Fix 2: Request Timeout & Validation
Update `NewForwarder` to enforce a total timeout and validate inputs.

```go
func NewForwarder(logger *slog.Logger, connectTimeoutSec int) *Forwarder {
    if connectTimeoutSec <= 0 {
        connectTimeoutSec = 30
    }
    
    // Add a total request timeout (e.g., 5 minutes) to prevent hanging
    totalTimeout := 5 * time.Minute 

    return &Forwarder{
        client: &http.Client{
            Timeout: totalTimeout, // Critical addition
            Transport: createSafeTransport(), // Use the SSRF-safe transport
        },
        logger:         logger.With("subsystem", "forwarder"),
        connectTimeout: time.Duration(connectTimeoutSec) * time.Second,
    }
}
```

#### Fix 3: Input Sanitization in `ForwardCurrentTurn`
Ensure the `system` message is not blindly forwarded.

```go
// Add a flag or policy check before including system messages
// if !policy.AllowSystemMessageForward {
//     // Skip system message
// }
```

#### Fix 4: Secure Logging
Avoid logging the raw error body which might contain user data.

```go
// Instead of:
// "body", string(errBody),

// Use:
"error_body_length", len(errBody),
// Or redact specific patterns
```

### Summary of Findings

| Category | Severity | Issue | Status |
| :--- | :--- | :--- | :--- |
| **SSRF** | **Critical** | Unvalidated `peer.Address` allows internal network access. | **Open** |
| **DoS** | **High** | No total request timeout; potential for memory exhaustion via large SSE lines. | **Open** |
| **Auth** | **High** | No peer authentication; trust based solely on `Peer` object existence. | **Open** |
| **Exfil** | **Medium** | System prompts and internal NodeIDs are forwarded/logged. | **Open** |
| **Timing** | **Low** | Latency metrics and error timing leak topology info. | **Open** |

**Conclusion:** The current implementation is **unsafe for production** in a public or semi-trusted P2P mesh. The SSRF vulnerability alone allows an attacker to pivot into the internal network of any node running this forwarder. Immediate remediation of the `peer.Address` validation and addition of request timeouts is required.