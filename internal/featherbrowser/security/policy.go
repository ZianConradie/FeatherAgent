// Package security provides shared security policy primitives: offline
// enforcement, private-network protection, URL validation and TLS validation.
package security

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Sentinel errors for security policy failures.
var (
	ErrOffline               = errors.New("offline mode prohibits all external network requests")
	ErrBlockedPrivateNetwork = errors.New("private-network access is blocked by default")
	ErrInvalidURL            = errors.New("invalid URL")
	ErrInvalidTLS            = errors.New("invalid TLS configuration")
	ErrInvalidAddress        = errors.New("invalid network address")
)

const maxCAFileBytes = 4 << 20 // 4 MiB

// blockedPrefixes covers non-public special-use ranges not already covered by
// netip.Addr classification. IPv4-mapped IPv6 addresses are unmapped first.
var blockedPrefixes = mustPrefixes(
	"0.0.0.0/8",       // "This network" (RFC 1122)
	"100.64.0.0/10",   // Carrier-grade NAT (RFC 6598)
	"192.0.0.0/24",    // IETF protocol assignments
	"192.0.2.0/24",    // Documentation (TEST-NET-1)
	"192.88.99.0/24",  // Deprecated 6to4 relay anycast (RFC 7526)
	"198.18.0.0/15",   // Benchmarking
	"198.51.100.0/24", // Documentation (TEST-NET-2)
	"203.0.113.0/24",  // Documentation (TEST-NET-3)
	"240.0.0.0/4",     // Reserved
	"255.255.255.255/32",
	"64:ff9b::/96",   // NAT64 well-known prefix (RFC 6052)
	"64:ff9b:1::/48", // Local-use NAT64 prefix (RFC 8215)
	"100::/64",       // Discard-only (RFC 6666)
	"2001::/32",      // Teredo (RFC 4380)
	"2001:2::/48",    // Benchmarking (RFC 5180)
	"2001:10::/28",   // ORCHID (RFC 4843)
	"2001:20::/28",   // ORCHIDv2 (RFC 7343)
	"2001:db8::/32",  // Documentation
	"2002::/16",      // 6to4 (RFC 3056)
	"fec0::/10",      // Deprecated site-local
)

func mustPrefixes(values ...string) []netip.Prefix {
	prefixes := make([]netip.Prefix, 0, len(values))
	for _, value := range values {
		prefix, err := netip.ParsePrefix(value)
		if err != nil {
			panic(err)
		}
		prefixes = append(prefixes, prefix)
	}
	return prefixes
}

// Policy controls security-sensitive network behavior. The zero value blocks
// private networks, keeps TLS verification enabled and does not enable offline
// mode.
type Policy struct {
	Offline             bool
	AllowPrivateNetwork bool
	TLSCAFile           string
	// Resolver permits controlled DNS environments. The default is the system
	// resolver. Every returned address is checked before the numeric address is
	// dialed, preventing a hostname from being resolved again after validation.
	Resolver interface {
		LookupNetIP(context.Context, string, string) ([]netip.Addr, error)
	}
}

// CheckOffline returns ErrOffline when offline mode is enabled.
func (p Policy) CheckOffline() error {
	if p.Offline {
		return ErrOffline
	}
	return nil
}

// IsBlockedIP reports whether an address is private, local, special-use or
// otherwise not a public global-unicast destination.
func IsBlockedIP(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	addr = addr.Unmap()
	if addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() ||
		!addr.IsGlobalUnicast() {
		return true
	}
	for _, prefix := range blockedPrefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// ValidateURL parses and validates an HTTP or HTTPS URL, returning a normalized
// copy with a lowercase scheme and host. Fragments are preserved because URL
// normalization for search deduplication belongs to later milestones.
func ValidateURL(raw string) (*url.URL, error) {
	if strings.TrimSpace(raw) != raw || raw == "" {
		return nil, fmt.Errorf("%w: empty or contains surrounding whitespace", ErrInvalidURL)
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: malformed URL", ErrInvalidURL)
	}
	if parsed.User != nil {
		return nil, fmt.Errorf("%w: URL credentials are not supported", ErrInvalidURL)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("%w: unsupported scheme %q", ErrInvalidURL, parsed.Scheme)
	}
	if parsed.Opaque != "" {
		return nil, fmt.Errorf("%w: opaque URLs are not supported", ErrInvalidURL)
	}
	host := parsed.Hostname()
	if host == "" {
		return nil, fmt.Errorf("%w: missing host", ErrInvalidURL)
	}
	if strings.ContainsAny(host, " \t\r\n") {
		return nil, fmt.Errorf("%w: invalid host", ErrInvalidURL)
	}
	if port := parsed.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return nil, fmt.Errorf("%w: invalid port %q", ErrInvalidURL, port)
		}
	}
	normalized := *parsed
	normalized.Scheme = scheme
	normalized.Host = strings.ToLower(parsed.Host)
	return &normalized, nil
}

// TLSConfig returns a TLS configuration with certificate verification enabled.
// A configured CA file appends trusted certificates to the system pool.
func (p Policy) TLSConfig() (*tls.Config, error) {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if p.TLSCAFile == "" {
		return cfg, nil
	}
	data, err := readBoundedFile(p.TLSCAFile, maxCAFileBytes)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidTLS, err)
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM(data) {
		return nil, fmt.Errorf("%w: CA file %q contains no valid PEM certificates", ErrInvalidTLS, p.TLSCAFile)
	}
	cfg.RootCAs = pool
	return cfg, nil
}

func readBoundedFile(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("file exceeds %d byte limit", maxBytes)
	}
	return data, nil
}

// DialContext resolves and validates the destination before dialing the
// validated IP address. Offline mode fails before DNS resolution or dialing.
func (p Policy) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	if err := p.CheckOffline(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if network != "tcp" && network != "tcp4" && network != "tcp6" {
		return nil, fmt.Errorf("%w: unsupported network %q", ErrInvalidAddress, network)
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidAddress, err)
	}
	if host == "" || port == "" {
		return nil, fmt.Errorf("%w: missing host or port", ErrInvalidAddress)
	}
	portNumber, err := strconv.Atoi(port)
	if err != nil || portNumber < 1 || portNumber > 65535 {
		return nil, fmt.Errorf("%w: invalid port %q", ErrInvalidAddress, port)
	}

	addrs, err := p.resolve(ctx, host)
	if err != nil {
		return nil, err
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("%w: no addresses for %q", ErrInvalidAddress, host)
	}
	for _, addr := range addrs {
		if !p.AllowPrivateNetwork && IsBlockedIP(addr) {
			return nil, fmt.Errorf("%w: %s resolves to %s", ErrBlockedPrivateNetwork, host, addr.Unmap())
		}
	}

	dialer := &net.Dialer{KeepAlive: 30 * time.Second}
	var lastErr error
	for _, addr := range addrs {
		conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(addr.String(), port))
		if dialErr == nil {
			return conn, nil
		}
		lastErr = dialErr
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("%w: unable to dial %q", ErrInvalidAddress, host)
	}
	return nil, lastErr
}

func (p Policy) resolve(ctx context.Context, host string) ([]netip.Addr, error) {
	if addr, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{addr}, nil
	}
	resolver := p.Resolver
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	addrs, err := resolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, fmt.Errorf("%w: resolve %q: %w", ErrInvalidAddress, host, err)
	}
	return addrs, nil
}
