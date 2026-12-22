package search

import (
	"net/netip"
	"net/url"
	"sort"
	"strings"

	"github.com/featheragent/featheragent/internal/featherbrowser/security"
)

const maxResultURLBytes = 16 * 1024

var trackingParameters = map[string]bool{
	"fbclid":  true,
	"gclid":   true,
	"igshid":  true,
	"mc_cid":  true,
	"mc_eid":  true,
	"msclkid": true,
	"yclid":   true,
	"_ga":     true,
	"_gl":     true,
}

func isTrackingParameter(key string) bool {
	lower := strings.ToLower(key)
	return strings.HasPrefix(lower, "utm_") || trackingParameters[lower]
}

// CanonicalizeURL validates and normalizes a search result URL and returns both
// a display URL and a canonical deduplication key. It removes fragments,
// default ports, tracking query parameters, trailing slashes (except root),
// normalizes scheme/host/query ordering and treats a leading "www." as
// equivalent for deduplication. URLs containing userinfo are rejected.
func CanonicalizeURL(raw string) (normalized string, canonical string, ok bool) {
	if len(raw) > maxResultURLBytes {
		return "", "", false
	}
	parsed, err := security.ValidateURL(raw)
	if err != nil || parsed.User != nil {
		return "", "", false
	}

	u := *parsed
	u.Fragment = ""
	u.RawFragment = ""

	host := strings.ToLower(u.Hostname())
	if host == "" || (strings.Contains(host, ":") && !validIPv6Host(host)) {
		return "", "", false
	}
	port := u.Port()
	if (u.Scheme == "http" && port == "80") || (u.Scheme == "https" && port == "443") {
		port = ""
	}
	hostPort := host
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		hostPort = "[" + host + "]"
	}
	if port != "" {
		hostPort += ":" + port
	}
	u.Host = hostPort

	if u.Path == "" {
		u.Path = "/"
	} else {
		u.Path = strings.TrimRight(u.Path, "/")
		if u.Path == "" {
			u.Path = "/"
		}
	}
	u.RawPath = ""

	u.RawQuery = normalizedQuery(u.Query())
	u.ForceQuery = false
	normalized = u.String()

	canonicalCopy := u
	canonicalHost := strings.TrimPrefix(host, "www.")
	if canonicalHost == "" {
		canonicalHost = host
	}
	canonicalPort := hostPort
	if canonicalHost != host {
		canonicalPort = canonicalHost
		if strings.Contains(canonicalHost, ":") && !strings.HasPrefix(canonicalHost, "[") {
			canonicalPort = "[" + canonicalHost + "]"
		}
		if port != "" {
			canonicalPort += ":" + port
		}
	}
	canonicalCopy.Host = canonicalPort
	canonical = canonicalCopy.String()
	return normalized, canonical, true
}

func validIPv6Host(host string) bool {
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.Is6()
}

func normalizedQuery(values url.Values) string {
	filtered := make(url.Values, len(values))
	for key, list := range values {
		if isTrackingParameter(key) {
			continue
		}
		copied := append([]string(nil), list...)
		sort.Strings(copied)
		filtered[key] = copied
	}
	return filtered.Encode()
}
