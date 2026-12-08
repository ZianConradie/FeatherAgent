package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	defaultFetchBytes = 5 << 20
	defaultFetchLimit = 64 << 10
)

type FetchedPage struct {
	URL         string
	HTML        []byte
	ContentType string
}

type PageFetcher interface {
	Fetch(context.Context, string) (FetchedPage, error)
}

// SafeFetcher rejects private/internal destinations at URL validation, DNS
// resolution, connection time and every redirect. Proxy environment settings
// are ignored so a proxy cannot bypass the destination checks.
type SafeFetcher struct {
	Client   *http.Client
	MaxBytes int64
}

func NewSafeFetcher() *SafeFetcher {
	f := &SafeFetcher{MaxBytes: defaultFetchBytes}
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           f.dialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
		IdleConnTimeout:       30 * time.Second,
	}
	f.Client = &http.Client{
		Transport: transport,
		Timeout:   30 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("too many redirects")
			}
			_, err := ValidatePublicURL(req.URL.String())
			return err
		},
	}
	return f
}

func (f *SafeFetcher) Fetch(ctx context.Context, rawURL string) (FetchedPage, error) {
	parsed, err := ValidatePublicURL(rawURL)
	if err != nil {
		return FetchedPage{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return FetchedPage{}, err
	}
	req.Header.Set("User-Agent", "FeatherAgent/0.1 (+https://github.com/ZianConradie/FeatherAgent)")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,text/plain;q=0.9")
	client := f.Client
	if client == nil {
		client = NewSafeFetcher().Client
	}
	resp, err := client.Do(req)
	if err != nil {
		return FetchedPage{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return FetchedPage{}, fmt.Errorf("web page returned HTTP %d", resp.StatusCode)
	}
	if _, err := ValidatePublicURL(resp.Request.URL.String()); err != nil {
		return FetchedPage{}, fmt.Errorf("redirect destination rejected: %w", err)
	}
	contentType := strings.ToLower(strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0]))
	switch contentType {
	case "", "text/html", "application/xhtml+xml", "text/plain":
	default:
		return FetchedPage{}, fmt.Errorf("unsupported web content type %q", contentType)
	}
	maxBytes := f.MaxBytes
	if maxBytes <= 0 {
		maxBytes = defaultFetchBytes
	}
	if resp.ContentLength > maxBytes {
		return FetchedPage{}, fmt.Errorf("web page exceeds %d-byte limit", maxBytes)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return FetchedPage{}, err
	}
	if int64(len(data)) > maxBytes {
		return FetchedPage{}, fmt.Errorf("web page exceeds %d-byte limit", maxBytes)
	}
	return FetchedPage{URL: resp.Request.URL.String(), HTML: data, ContentType: contentType}, nil
}

func (f *SafeFetcher) dialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("resolve %s: %w", host, err)
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	for _, candidate := range ips {
		if blockedIP(candidate.IP) {
			continue
		}
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(candidate.IP.String(), port))
		if err == nil {
			return conn, nil
		}
	}
	return nil, fmt.Errorf("host %s has no permitted public address", host)
}

// ValidatePublicURL rejects credentials, non-HTTP(S) schemes, local names and
// every DNS answer that is private, loopback, link-local, multicast or
// otherwise non-public.
func ValidatePublicURL(raw string) (*url.URL, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, fmt.Errorf("invalid URL: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, errors.New("only public HTTP(S) URLs are supported")
	}
	if parsed.User != nil {
		return nil, errors.New("URL credentials are not allowed")
	}
	host := strings.TrimSuffix(strings.ToLower(parsed.Hostname()), ".")
	if host == "" {
		return nil, errors.New("URL host is required")
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return nil, errors.New("private or internal host names are not allowed")
	}
	if port := parsed.Port(); port != "" && port != "80" && port != "443" {
		return nil, errors.New("only HTTP and HTTPS default ports are allowed")
	}
	if ip := net.ParseIP(host); ip != nil {
		if blockedIP(ip) {
			return nil, errors.New("private or internal IP addresses are not allowed")
		}
		return parsed, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("resolve %s: %w", host, err)
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("host %s has no addresses", host)
	}
	for _, candidate := range ips {
		if blockedIP(candidate.IP) {
			return nil, fmt.Errorf("host %s resolves to a private or internal address", host)
		}
	}
	return parsed, nil
}

func blockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() || ip.IsMulticast() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		switch {
		case v4[0] == 0:
			return true
		case v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127: // carrier-grade NAT
			return true
		case v4[0] == 192 && v4[1] == 0 && v4[2] == 0: // IETF protocol assignments
			return true
		case v4[0] == 192 && v4[1] == 0 && v4[2] == 2: // TEST-NET-1
			return true
		case v4[0] == 198 && (v4[1] == 18 || v4[1] == 19): // benchmarking
			return true
		case v4[0] == 198 && v4[1] == 51 && v4[2] == 100: // TEST-NET-2
			return true
		case v4[0] == 203 && v4[1] == 0 && v4[2] == 113: // TEST-NET-3
			return true
		case v4[0] >= 240: // reserved
			return true
		}
		return false
	}
	// IPv6 documentation and IPv4-mapped IPv6 are never public destinations.
	if strings.HasPrefix(strings.ToLower(ip.String()), "2001:db8:") {
		return true
	}
	return false
}

var dataImage = regexp.MustCompile(`!\[([^\]]*)\]\(data:[^)]+\)`)

// CleanMarkdown removes inline base64 payloads that are useless to a terminal
// reader while retaining the surrounding extracted text.
func CleanMarkdown(text string) string {
	text = dataImage.ReplaceAllString(text, "[image omitted: $1]")
	return strings.TrimSpace(text)
}

// Paginate returns a bounded page of Markdown lines and the next one-based
// offset. Negative offsets count from the end.
func Paginate(text string, offset, limit, maxBytes int) (body string, next, total int, truncated bool) {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	total = len(lines)
	if offset == 0 {
		offset = 1
	}
	start := offset - 1
	if offset < 0 {
		start = total + offset
	}
	if start < 0 {
		start = 0
	}
	if start > total {
		start = total
	}
	if limit <= 0 {
		limit = 500
	}
	if limit > 2000 {
		limit = 2000
	}
	if maxBytes <= 0 {
		maxBytes = defaultFetchLimit
	}
	end := start
	var out strings.Builder
	for end < total && end-start < limit {
		line := lines[end]
		if out.Len()+len(line)+1 > maxBytes {
			break
		}
		if out.Len() > 0 {
			out.WriteByte('\n')
		}
		out.WriteString(line)
		end++
	}
	next = end + 1
	truncated = end < total
	return out.String(), next, total, truncated
}
