// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package mesh

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"
)

// ============================================================================
// CONSTANTS
// ============================================================================

const (
	// ssdpMulticastAddr is the standard SSDP multicast address for UPnP discovery.
	ssdpMulticastAddr = "239.255.255.250:1900"

	// ssdpDiscoverTimeout is how long to wait for UPnP gateway responses.
	ssdpDiscoverTimeout = 3 * time.Second

	// stunDefaultServer is the default STUN server used for NAT discovery.
	stunDefaultServer = "stun.l.google.com:19302"

	// stunTimeout is how long to wait for a STUN response.
	stunTimeout = 5 * time.Second

	// stunMagicCookie is the STUN magic cookie defined in RFC 5389.
	stunMagicCookie = 0x2112A442

	// stunBindingRequest is the STUN Binding Request message type.
	stunBindingRequest = 0x0001

	// stunBindingResponse is the STUN Binding Success Response message type.
	stunBindingResponse = 0x0101

	// stunAttrXORMappedAddress is the XOR-MAPPED-ADDRESS attribute type (RFC 5389).
	stunAttrXORMappedAddress = 0x0020

	// stunAttrMappedAddress is the legacy MAPPED-ADDRESS attribute type.
	stunAttrMappedAddress = 0x0001

	// stunHeaderSize is the fixed size of a STUN message header in bytes.
	stunHeaderSize = 20

	// stunIPv4Family is the address family for IPv4 in STUN attributes.
	stunIPv4Family = 0x01
)

// ============================================================================
// UPNP PORT MAPPING
// ============================================================================

// UPnPMapper manages UPnP/IGD port mappings for NAT traversal. It discovers
// the local gateway's WANIPConnection service via SSDP, then issues SOAP
// requests to add/remove port mappings and query the external IP address.
type UPnPMapper struct {
	localPort  int
	mappedPort int
	gatewayURL string
	logger     *slog.Logger
}

// NewUPnPMapper creates a new UPnP mapper for the given local port.
func NewUPnPMapper(localPort int, logger *slog.Logger) *UPnPMapper {
	return &UPnPMapper{
		localPort: localPort,
		logger:    logger.With("subsystem", "upnp"),
	}
}

// DiscoverGateway sends an M-SEARCH multicast to discover a UPnP Internet
// Gateway Device on the local network. It parses the SSDP response to extract
// the WANIPConnection control URL.
func (u *UPnPMapper) DiscoverGateway(ctx context.Context) error {
	addr, err := net.ResolveUDPAddr("udp4", ssdpMulticastAddr)
	if err != nil {
		return fmt.Errorf("mesh/upnp: resolve SSDP addr: %w", err)
	}

	conn, err := net.ListenUDP("udp4", nil)
	if err != nil {
		return fmt.Errorf("mesh/upnp: open UDP socket: %w", err)
	}
	defer conn.Close()

	// Build the M-SEARCH request per UPnP Device Architecture 1.1.
	msearch := "M-SEARCH * HTTP/1.1\r\n" +
		"HOST: 239.255.255.250:1900\r\n" +
		"MAN: \"ssdp:discover\"\r\n" +
		"MX: 3\r\n" +
		"ST: urn:schemas-upnp-org:service:WANIPConnection:1\r\n" +
		"\r\n"

	if _, err = conn.WriteToUDP([]byte(msearch), addr); err != nil {
		return fmt.Errorf("mesh/upnp: send M-SEARCH: %w", err)
	}

	// Wait for a response within the timeout or context cancellation.
	deadline := time.Now().Add(ssdpDiscoverTimeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	conn.SetReadDeadline(deadline)

	buf := make([]byte, 4096)
	n, _, err := conn.ReadFromUDP(buf)
	if err != nil {
		return fmt.Errorf("mesh/upnp: no gateway response: %w", err)
	}

	response := string(buf[:n])

	// Parse the LOCATION header from the SSDP response.
	location := parseHTTPHeader(response, "LOCATION")
	if location == "" {
		location = parseHTTPHeader(response, "Location")
	}
	if location == "" {
		return fmt.Errorf("mesh/upnp: no LOCATION header in SSDP response")
	}

	// Fetch the device description XML and extract the control URL.
	controlURL, err := u.fetchControlURL(ctx, location)
	if err != nil {
		return fmt.Errorf("mesh/upnp: fetch control URL: %w", err)
	}

	u.gatewayURL = controlURL
	u.logger.Info("UPnP gateway discovered", "control_url", controlURL)
	return nil
}

// AddMapping requests the gateway to forward an external port to our internal
// port. The protocol must be "TCP" or "UDP". leaseDuration is in seconds;
// 0 means permanent (until explicitly removed).
func (u *UPnPMapper) AddMapping(ctx context.Context, externalPort, internalPort int, protocol, description string, leaseDuration int) error {
	if u.gatewayURL == "" {
		return fmt.Errorf("mesh/upnp: gateway not discovered, call DiscoverGateway first")
	}

	localIP, err := getLocalIP()
	if err != nil {
		return fmt.Errorf("mesh/upnp: get local IP: %w", err)
	}

	body := fmt.Sprintf(`<?xml version="1.0"?>
<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"
  s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/">
  <s:Body>
    <u:AddPortMapping xmlns:u="urn:schemas-upnp-org:service:WANIPConnection:1">
      <NewRemoteHost></NewRemoteHost>
      <NewExternalPort>%d</NewExternalPort>
      <NewProtocol>%s</NewProtocol>
      <NewInternalPort>%d</NewInternalPort>
      <NewInternalClient>%s</NewInternalClient>
      <NewEnabled>1</NewEnabled>
      <NewPortMappingDescription>%s</NewPortMappingDescription>
      <NewLeaseDuration>%d</NewLeaseDuration>
    </u:AddPortMapping>
  </s:Body>
</s:Envelope>`, externalPort, protocol, internalPort, localIP, description, leaseDuration)

	err = u.soapRequest(ctx, "AddPortMapping", body)
	if err != nil {
		return fmt.Errorf("mesh/upnp: add mapping %d->%d/%s: %w", externalPort, internalPort, protocol, err)
	}

	u.mappedPort = externalPort
	u.logger.Info("UPnP port mapping added",
		"external_port", externalPort,
		"internal_port", internalPort,
		"protocol", protocol,
		"description", description,
	)
	return nil
}

// RemoveMapping removes a previously-added port mapping from the gateway.
func (u *UPnPMapper) RemoveMapping(ctx context.Context, externalPort int, protocol string) error {
	if u.gatewayURL == "" {
		return fmt.Errorf("mesh/upnp: gateway not discovered")
	}

	body := fmt.Sprintf(`<?xml version="1.0"?>
<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"
  s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/">
  <s:Body>
    <u:DeletePortMapping xmlns:u="urn:schemas-upnp-org:service:WANIPConnection:1">
      <NewRemoteHost></NewRemoteHost>
      <NewExternalPort>%d</NewExternalPort>
      <NewProtocol>%s</NewProtocol>
    </u:DeletePortMapping>
  </s:Body>
</s:Envelope>`, externalPort, protocol)

	err := u.soapRequest(ctx, "DeletePortMapping", body)
	if err != nil {
		return fmt.Errorf("mesh/upnp: remove mapping %d/%s: %w", externalPort, protocol, err)
	}

	u.logger.Info("UPnP port mapping removed",
		"external_port", externalPort,
		"protocol", protocol,
	)
	u.mappedPort = 0
	return nil
}

// GetExternalIP queries the gateway for its externally-facing IP address.
func (u *UPnPMapper) GetExternalIP(ctx context.Context) (string, error) {
	if u.gatewayURL == "" {
		return "", fmt.Errorf("mesh/upnp: gateway not discovered")
	}

	body := `<?xml version="1.0"?>
<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"
  s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/">
  <s:Body>
    <u:GetExternalIPAddress xmlns:u="urn:schemas-upnp-org:service:WANIPConnection:1">
    </u:GetExternalIPAddress>
  </s:Body>
</s:Envelope>`

	resp, err := u.soapRequestWithResponse(ctx, "GetExternalIPAddress", body)
	if err != nil {
		return "", fmt.Errorf("mesh/upnp: get external IP: %w", err)
	}

	// Parse the external IP from the SOAP response. We look for the
	// <NewExternalIPAddress> element without pulling in encoding/xml
	// to keep dependencies minimal.
	ip := extractXMLValue(resp, "NewExternalIPAddress")
	if ip == "" {
		return "", fmt.Errorf("mesh/upnp: NewExternalIPAddress not found in response")
	}

	return ip, nil
}

// Close removes any active port mapping. Safe to call multiple times.
func (u *UPnPMapper) Close() {
	if u.mappedPort == 0 || u.gatewayURL == "" {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := u.RemoveMapping(ctx, u.mappedPort, "TCP"); err != nil {
		u.logger.Warn("UPnP cleanup failed", "error", err)
	}
}

// ============================================================================
// UPNP INTERNALS
// ============================================================================

// fetchControlURL retrieves the UPnP device description XML from the given
// location URL and extracts the WANIPConnection control URL.
func (u *UPnPMapper) fetchControlURL(ctx context.Context, location string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, location, nil)
	if err != nil {
		return "", err
	}

	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return "", err
	}

	xml := string(body)

	// Find the WANIPConnection service section and extract the controlURL.
	// We search for the service type, then find the <controlURL> element
	// that follows it.
	serviceTag := "urn:schemas-upnp-org:service:WANIPConnection:1"
	idx := strings.Index(xml, serviceTag)
	if idx == -1 {
		return "", fmt.Errorf("WANIPConnection service not found in device description")
	}

	remainder := xml[idx:]
	controlURL := extractXMLValue(remainder, "controlURL")
	if controlURL == "" {
		return "", fmt.Errorf("controlURL not found in WANIPConnection service block")
	}

	// If the control URL is relative, resolve it against the location base.
	if !strings.HasPrefix(controlURL, "http") {
		base := location
		if lastSlash := strings.LastIndex(base, "/"); lastSlash > 7 {
			base = base[:lastSlash]
		}
		if !strings.HasPrefix(controlURL, "/") {
			controlURL = "/" + controlURL
		}
		controlURL = base + controlURL
	}

	return controlURL, nil
}

// soapRequest sends a SOAP request and checks for a successful response.
func (u *UPnPMapper) soapRequest(ctx context.Context, action, body string) error {
	_, err := u.soapRequestWithResponse(ctx, action, body)
	return err
}

// soapRequestWithResponse sends a SOAP request and returns the response body.
func (u *UPnPMapper) soapRequestWithResponse(ctx context.Context, action, body string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.gatewayURL, strings.NewReader(body))
	if err != nil {
		return "", err
	}

	req.Header.Set("Content-Type", "text/xml; charset=\"utf-8\"")
	req.Header.Set("SOAPAction", fmt.Sprintf("\"urn:schemas-upnp-org:service:WANIPConnection:1#%s\"", action))

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return "", err
	}

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("SOAP %s returned HTTP %d: %s", action, resp.StatusCode, string(respBody))
	}

	return string(respBody), nil
}

// ============================================================================
// STUN CLIENT
// ============================================================================

// STUNResult holds the result of a STUN Binding Request, revealing the
// public-facing IP and port as seen by the STUN server.
type STUNResult struct {
	// PublicIP is the reflexive transport address IP.
	PublicIP string

	// PublicPort is the reflexive transport address port.
	PublicPort int

	// NATType classifies the observed NAT behavior.
	// Possible values: "full-cone", "restricted", "symmetric", "unknown".
	NATType string
}

// STUNClient performs STUN Binding Requests per RFC 5389 to discover
// the node's public IP and port from behind a NAT.
type STUNClient struct {
	serverAddr string
	logger     *slog.Logger
}

// NewSTUNClient creates a STUN client. If serverAddr is empty, the default
// Google STUN server is used.
func NewSTUNClient(serverAddr string, logger *slog.Logger) *STUNClient {
	if serverAddr == "" {
		serverAddr = stunDefaultServer
	}
	return &STUNClient{
		serverAddr: serverAddr,
		logger:     logger.With("subsystem", "stun"),
	}
}

// Discover sends a STUN Binding Request and parses the response to extract
// the XOR-MAPPED-ADDRESS (or MAPPED-ADDRESS as fallback). The result reveals
// the public IP and port as observed by the STUN server.
func (s *STUNClient) Discover(ctx context.Context) (*STUNResult, error) {
	// Resolve the STUN server address.
	raddr, err := net.ResolveUDPAddr("udp4", s.serverAddr)
	if err != nil {
		return nil, fmt.Errorf("mesh/stun: resolve server %s: %w", s.serverAddr, err)
	}

	// Bind a local UDP socket. The OS assigns an ephemeral port.
	conn, err := net.ListenUDP("udp4", nil)
	if err != nil {
		return nil, fmt.Errorf("mesh/stun: open UDP socket: %w", err)
	}
	defer conn.Close()

	// Build the STUN Binding Request (RFC 5389 Section 6).
	// Header: 2 bytes type + 2 bytes length + 4 bytes magic cookie + 12 bytes txn ID.
	txnID := make([]byte, 12)
	if _, err = rand.Read(txnID); err != nil {
		return nil, fmt.Errorf("mesh/stun: generate transaction ID: %w", err)
	}

	request := make([]byte, stunHeaderSize)
	binary.BigEndian.PutUint16(request[0:2], stunBindingRequest)
	binary.BigEndian.PutUint16(request[2:4], 0) // Message length (no attributes).
	binary.BigEndian.PutUint32(request[4:8], stunMagicCookie)
	copy(request[8:20], txnID)

	// Send the request.
	if _, err = conn.WriteToUDP(request, raddr); err != nil {
		return nil, fmt.Errorf("mesh/stun: send binding request: %w", err)
	}

	// Wait for the response.
	deadline := time.Now().Add(stunTimeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	conn.SetReadDeadline(deadline)

	buf := make([]byte, 1024)
	n, _, err := conn.ReadFromUDP(buf)
	if err != nil {
		return nil, fmt.Errorf("mesh/stun: no response from %s: %w", s.serverAddr, err)
	}

	if n < stunHeaderSize {
		return nil, fmt.Errorf("mesh/stun: response too short (%d bytes)", n)
	}

	// Validate the response header.
	respType := binary.BigEndian.Uint16(buf[0:2])
	if respType != stunBindingResponse {
		return nil, fmt.Errorf("mesh/stun: unexpected response type 0x%04X", respType)
	}

	respMagic := binary.BigEndian.Uint32(buf[4:8])
	if respMagic != stunMagicCookie {
		return nil, fmt.Errorf("mesh/stun: invalid magic cookie 0x%08X", respMagic)
	}

	// Verify transaction ID matches.
	if !bytes.Equal(buf[8:20], txnID) {
		return nil, fmt.Errorf("mesh/stun: transaction ID mismatch")
	}

	// Parse attributes from the response body.
	msgLen := binary.BigEndian.Uint16(buf[2:4])
	if int(msgLen)+stunHeaderSize > n {
		return nil, fmt.Errorf("mesh/stun: message length %d exceeds packet size %d", msgLen, n)
	}

	result, err := s.parseAttributes(buf[stunHeaderSize:stunHeaderSize+int(msgLen)], txnID)
	if err != nil {
		return nil, err
	}

	s.logger.Info("STUN discovery complete",
		"public_ip", result.PublicIP,
		"public_port", result.PublicPort,
		"nat_type", result.NATType,
		"server", s.serverAddr,
	)

	return result, nil
}

// parseAttributes walks through the STUN attribute TLV list, looking for
// XOR-MAPPED-ADDRESS (preferred) or MAPPED-ADDRESS (fallback).
func (s *STUNClient) parseAttributes(data []byte, txnID []byte) (*STUNResult, error) {
	var result *STUNResult

	offset := 0
	for offset+4 <= len(data) {
		attrType := binary.BigEndian.Uint16(data[offset : offset+2])
		attrLen := int(binary.BigEndian.Uint16(data[offset+2 : offset+4]))
		offset += 4

		if offset+attrLen > len(data) {
			break
		}

		attrValue := data[offset : offset+attrLen]

		switch attrType {
		case stunAttrXORMappedAddress:
			r, err := s.parseXORMappedAddress(attrValue, txnID)
			if err == nil {
				// XOR-MAPPED-ADDRESS takes priority; return immediately.
				r.NATType = "unknown" // Single-probe cannot determine type.
				return r, nil
			}
			s.logger.Warn("failed to parse XOR-MAPPED-ADDRESS", "error", err)

		case stunAttrMappedAddress:
			r, err := s.parseMappedAddress(attrValue)
			if err == nil {
				result = r
				result.NATType = "unknown"
			}
		}

		// Advance to the next attribute, accounting for 4-byte padding.
		offset += attrLen
		if pad := attrLen % 4; pad != 0 {
			offset += 4 - pad
		}
	}

	if result != nil {
		return result, nil
	}

	return nil, fmt.Errorf("mesh/stun: no MAPPED-ADDRESS or XOR-MAPPED-ADDRESS in response")
}

// parseXORMappedAddress decodes an XOR-MAPPED-ADDRESS attribute (RFC 5389
// Section 15.2). The port is XORed with the upper 16 bits of the magic
// cookie, and the IPv4 address is XORed with the full magic cookie.
func (s *STUNClient) parseXORMappedAddress(data []byte, txnID []byte) (*STUNResult, error) {
	if len(data) < 8 {
		return nil, fmt.Errorf("XOR-MAPPED-ADDRESS too short (%d bytes)", len(data))
	}

	family := data[1]
	if family != stunIPv4Family {
		return nil, fmt.Errorf("unsupported address family 0x%02X (only IPv4 supported)", family)
	}

	// XOR the port with the upper 16 bits of the magic cookie.
	xPort := binary.BigEndian.Uint16(data[2:4])
	port := xPort ^ uint16(stunMagicCookie>>16)

	// XOR the IPv4 address with the full magic cookie.
	xIP := binary.BigEndian.Uint32(data[4:8])
	ip := xIP ^ stunMagicCookie

	ipAddr := net.IPv4(byte(ip>>24), byte(ip>>16), byte(ip>>8), byte(ip))

	return &STUNResult{
		PublicIP:   ipAddr.String(),
		PublicPort: int(port),
	}, nil
}

// parseMappedAddress decodes a legacy MAPPED-ADDRESS attribute (RFC 5389
// Section 15.1). No XOR is applied.
func (s *STUNClient) parseMappedAddress(data []byte) (*STUNResult, error) {
	if len(data) < 8 {
		return nil, fmt.Errorf("MAPPED-ADDRESS too short (%d bytes)", len(data))
	}

	family := data[1]
	if family != stunIPv4Family {
		return nil, fmt.Errorf("unsupported address family 0x%02X", family)
	}

	port := binary.BigEndian.Uint16(data[2:4])
	ip := net.IPv4(data[4], data[5], data[6], data[7])

	return &STUNResult{
		PublicIP:   ip.String(),
		PublicPort: int(port),
	}, nil
}

// ============================================================================
// NAT TRAVERSAL COORDINATOR
// ============================================================================

// NATInfo holds the combined result of NAT traversal probing, including the
// public address and which method succeeded.
type NATInfo struct {
	// PublicIP is the externally-visible IP address.
	PublicIP string

	// PublicPort is the externally-visible port.
	PublicPort int

	// Method indicates which mechanism provided the address:
	// "upnp", "stun", or "direct".
	Method string

	// Gateway is the UPnP gateway control URL, if discovered.
	Gateway string
}

// NATTraversal coordinates UPnP and STUN probing to determine the node's
// public-facing address for mesh advertisement. It tries UPnP first (which
// also creates a port mapping), falls back to STUN, and finally falls back
// to the local address if neither mechanism works.
type NATTraversal struct {
	upnp       *UPnPMapper
	stun       *STUNClient
	publicAddr string
	localPort  int
	logger     *slog.Logger
}

// NewNATTraversal creates a new NAT traversal coordinator for the given
// local listening port.
func NewNATTraversal(localPort int, logger *slog.Logger) *NATTraversal {
	return &NATTraversal{
		upnp:      NewUPnPMapper(localPort, logger),
		stun:      NewSTUNClient("", logger),
		localPort: localPort,
		logger:    logger.With("subsystem", "nat"),
	}
}

// Discover probes for the node's public address using all available methods.
// Strategy: UPnP first (creates a port mapping for inbound traffic), then
// STUN (read-only probe), then fall back to the local address.
func (n *NATTraversal) Discover(ctx context.Context) (*NATInfo, error) {
	// --- Attempt 1: UPnP ---
	info, err := n.tryUPnP(ctx)
	if err == nil {
		n.publicAddr = fmt.Sprintf("%s:%d", info.PublicIP, info.PublicPort)
		n.logger.Info("NAT traversal succeeded via UPnP",
			"public_addr", n.publicAddr,
			"gateway", info.Gateway,
		)
		return info, nil
	}
	n.logger.Warn("UPnP discovery failed, trying STUN", "error", err)

	// --- Attempt 2: STUN ---
	info, err = n.trySTUN(ctx)
	if err == nil {
		n.publicAddr = fmt.Sprintf("%s:%d", info.PublicIP, info.PublicPort)
		n.logger.Info("NAT traversal succeeded via STUN",
			"public_addr", n.publicAddr,
		)
		return info, nil
	}
	n.logger.Warn("STUN discovery failed, falling back to local address", "error", err)

	// --- Fallback: Local address ---
	info, err = n.fallbackLocal()
	if err != nil {
		return nil, fmt.Errorf("mesh/nat: all traversal methods failed: %w", err)
	}
	n.publicAddr = fmt.Sprintf("%s:%d", info.PublicIP, info.PublicPort)
	n.logger.Info("NAT traversal using local address (direct mode)",
		"public_addr", n.publicAddr,
	)
	return info, nil
}

// PublicAddress returns the discovered public "ip:port" string for mesh
// advertisement. Returns an empty string if Discover has not been called.
func (n *NATTraversal) PublicAddress() string {
	return n.publicAddr
}

// Close removes any UPnP port mappings created during discovery. Safe to
// call multiple times and safe to call if UPnP was never used.
func (n *NATTraversal) Close() {
	if n.upnp != nil {
		n.upnp.Close()
	}
}

// ============================================================================
// NAT TRAVERSAL INTERNALS
// ============================================================================

// tryUPnP attempts full UPnP-based NAT traversal: discover the gateway,
// add a port mapping, and query the external IP.
func (n *NATTraversal) tryUPnP(ctx context.Context) (*NATInfo, error) {
	if err := n.upnp.DiscoverGateway(ctx); err != nil {
		return nil, err
	}

	// Map the external port to our local port. Use the same port number
	// for simplicity; the gateway will reject if it is already taken.
	err := n.upnp.AddMapping(ctx, n.localPort, n.localPort, "TCP", "Mycelium Mesh", 3600)
	if err != nil {
		return nil, err
	}

	ip, err := n.upnp.GetExternalIP(ctx)
	if err != nil {
		return nil, err
	}

	return &NATInfo{
		PublicIP:   ip,
		PublicPort: n.localPort,
		Method:     "upnp",
		Gateway:    n.upnp.gatewayURL,
	}, nil
}

// trySTUN performs a STUN binding request to determine the public IP and port.
func (n *NATTraversal) trySTUN(ctx context.Context) (*NATInfo, error) {
	result, err := n.stun.Discover(ctx)
	if err != nil {
		return nil, err
	}

	return &NATInfo{
		PublicIP:   result.PublicIP,
		PublicPort: result.PublicPort,
		Method:     "stun",
	}, nil
}

// fallbackLocal returns the node's local non-loopback IP address as a
// last resort when neither UPnP nor STUN are available.
func (n *NATTraversal) fallbackLocal() (*NATInfo, error) {
	ip, err := getLocalIP()
	if err != nil {
		return nil, fmt.Errorf("mesh/nat: get local IP: %w", err)
	}

	return &NATInfo{
		PublicIP:   ip,
		PublicPort: n.localPort,
		Method:     "direct",
	}, nil
}

// ============================================================================
// HELPER FUNCTIONS
// ============================================================================

// parseHTTPHeader extracts the value of a named header from a raw HTTP
// response string. Returns empty string if the header is not found.
func parseHTTPHeader(response, header string) string {
	lines := strings.Split(response, "\r\n")
	prefix := header + ":"
	for _, line := range lines {
		if strings.HasPrefix(line, prefix) {
			return strings.TrimSpace(line[len(prefix):])
		}
	}
	return ""
}

// extractXMLValue extracts the text content of a simple XML element by tag
// name. This is a minimal parser that avoids pulling in encoding/xml for
// straightforward single-value extraction.
//
// Example: extractXMLValue("<Foo>bar</Foo>", "Foo") returns "bar".
func extractXMLValue(xml, tag string) string {
	openTag := "<" + tag + ">"
	closeTag := "</" + tag + ">"

	start := strings.Index(xml, openTag)
	if start == -1 {
		return ""
	}
	start += len(openTag)

	end := strings.Index(xml[start:], closeTag)
	if end == -1 {
		return ""
	}

	return strings.TrimSpace(xml[start : start+end])
}

// getLocalIP returns the preferred outbound local IPv4 address by dialing
// a public address (no actual connection is made for UDP).
func getLocalIP() (string, error) {
	conn, err := net.Dial("udp4", "8.8.8.8:53")
	if err != nil {
		return "", fmt.Errorf("determine local IP: %w", err)
	}
	defer conn.Close()

	localAddr := conn.LocalAddr().(*net.UDPAddr)
	return localAddr.IP.String(), nil
}
