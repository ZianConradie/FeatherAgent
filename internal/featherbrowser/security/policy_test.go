package security

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestIsBlockedIPSpecialUseRanges(t *testing.T) {
	blocked := []string{
		"0.0.0.0", "10.1.2.3", "100.64.1.2", "127.0.0.1", "169.254.1.2",
		"192.0.0.8", "192.0.2.1", "192.168.1.1", "192.88.99.1", "198.18.0.1",
		"198.51.100.1", "203.0.113.1", "224.0.0.1", "240.0.0.1", "255.255.255.255",
		"::", "::1", "::ffff:127.0.0.1", "64:ff9b::7f00:1", "64:ff9b:1::1",
		"100::1", "2001::1", "2001:2::1", "2001:10::1", "2001:20::1", "2001:db8::1",
		"2002::1", "fc00::1", "fe80::1", "fec0::1", "ff02::1",
	}
	for _, raw := range blocked {
		t.Run(raw, func(t *testing.T) {
			addr := netip.MustParseAddr(raw)
			if !IsBlockedIP(addr) {
				t.Fatalf("special-use address %s was allowed", addr)
			}
		})
	}
	for _, raw := range []string{"1.1.1.1", "8.8.8.8", "2606:4700:4700::1111"} {
		t.Run("public-"+raw, func(t *testing.T) {
			addr := netip.MustParseAddr(raw)
			if IsBlockedIP(addr) {
				t.Fatalf("public address %s was blocked", addr)
			}
		})
	}
}

func TestValidateURLRejectsUnsafeFormsAndNormalizes(t *testing.T) {
	for _, raw := range []string{
		"", " https://example.com", "https://example.com ", "file:///etc/passwd",
		"http://user:secret@example.com", "https:///missing-host", "http://example.com:0", "http://example.com:65536",
	} {
		t.Run(raw, func(t *testing.T) {
			if _, err := ValidateURL(raw); !errors.Is(err, ErrInvalidURL) {
				t.Fatalf("ValidateURL(%q) error = %v", raw, err)
			}
		})
	}
	got, err := ValidateURL("HTTPS://EXAMPLE.COM/path")
	if err != nil {
		t.Fatal(err)
	}
	if got.Scheme != "https" || got.Host != "example.com" || got.Path != "/path" {
		t.Fatalf("normalized URL = %s", got)
	}
}

func TestDialContextBlocksPrivateAndHonorsOfflineBeforeDial(t *testing.T) {
	private := Policy{}
	if _, err := private.DialContext(context.Background(), "tcp", "127.0.0.1:80"); !errors.Is(err, ErrBlockedPrivateNetwork) {
		t.Fatalf("private dial error = %v", err)
	}
	offline := Policy{Offline: true}
	if _, err := offline.DialContext(context.Background(), "tcp", "example.invalid:443"); !errors.Is(err, ErrOffline) {
		t.Fatalf("offline dial error = %v", err)
	}
	if _, err := private.DialContext(context.Background(), "udp", "127.0.0.1:80"); !errors.Is(err, ErrInvalidAddress) {
		t.Fatalf("unsupported network error = %v", err)
	}
}

type fixedResolver struct {
	addresses []netip.Addr
	lookups   int
}

func (r *fixedResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	r.lookups++
	return append([]netip.Addr(nil), r.addresses...), nil
}

func TestDialContextRejectsMixedPublicAndPrivateDNSAnswers(t *testing.T) {
	resolver := &fixedResolver{addresses: []netip.Addr{
		netip.MustParseAddr("93.184.216.34"),
		netip.MustParseAddr("127.0.0.1"),
	}}
	policy := Policy{Resolver: resolver}
	if _, err := policy.DialContext(context.Background(), "tcp", "rebind.example:443"); !errors.Is(err, ErrBlockedPrivateNetwork) {
		t.Fatalf("mixed DNS answer error = %v, want private-network block", err)
	}
	if resolver.lookups != 1 {
		t.Fatalf("DNS lookups = %d, want one validated resolution", resolver.lookups)
	}
}

func TestTLSConfigUsesVerifiedTLSAndBoundedAdditionalCA(t *testing.T) {
	defaultConfig, err := (Policy{}).TLSConfig()
	if err != nil || defaultConfig.MinVersion != tls.VersionTLS12 || defaultConfig.InsecureSkipVerify {
		t.Fatalf("default TLS config = %+v, %v", defaultConfig, err)
	}

	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	publicKey := key.Public()
	now := time.Now()
	certificate := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "FeatherAgent test CA"},
		NotBefore:    now.Add(-time.Minute), NotAfter: now.Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, certificate, certificate, publicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	caPath := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	custom, err := (Policy{TLSCAFile: caPath}).TLSConfig()
	if err != nil || custom.RootCAs == nil || custom.InsecureSkipVerify {
		t.Fatalf("custom TLS config = %+v, %v", custom, err)
	}

	for name, policy := range map[string]Policy{
		"missing file":   {TLSCAFile: filepath.Join(t.TempDir(), "missing.pem")},
		"invalid PEM":    {TLSCAFile: writeTestFile(t, "invalid.pem", []byte("not a certificate"))},
		"oversized file": {TLSCAFile: writeTestFile(t, "oversized.pem", make([]byte, maxCAFileBytes+1))},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := policy.TLSConfig(); !errors.Is(err, ErrInvalidTLS) {
				t.Fatalf("TLSConfig error = %v", err)
			}
		})
	}
}

func writeTestFile(t *testing.T, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
