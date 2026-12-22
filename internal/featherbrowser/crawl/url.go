package crawl

import (
	"errors"
	"net"
	"net/netip"
	"net/url"
	"strings"

	"github.com/featheragent/featheragent/internal/featherbrowser/security"
	"golang.org/x/net/publicsuffix"
)

var ErrURL = errors.New("invalid crawl URL")
var ErrScope = errors.New("URL outside crawl scope")

// Normalize preserves accepted path and query semantics while normalizing
// the authority and removing fragments. Ambiguous paths are rejected.
func Normalize(raw string) (string, error) {
	if len(raw) > 8192 {
		return "", ErrURL
	}
	u, err := security.ValidateURL(raw)
	if err != nil {
		return "", ErrURL
	}
	// Reject ambiguous paths that servers may decode or normalize differently
	// from robots matching. In particular, encoded separators and repeated
	// decoding can otherwise reach a disallowed path.
	escaped := strings.ToLower(u.EscapedPath())
	if strings.ContainsAny(u.Path, `\;`) || strings.Contains(escaped, "%2f") ||
		strings.Contains(escaped, "%5c") || strings.Contains(escaped, "%25") ||
		strings.Contains(escaped, "%3f") || strings.Contains(escaped, "%23") {
		return "", ErrURL
	}
	for _, part := range strings.Split(u.Path, "/") {
		if part == "." || part == ".." {
			return "", ErrURL
		}
	}
	// Do not place common credential-bearing URLs in crawl results or storage.
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return "", ErrURL
	}
	for key := range query {
		if strings.Contains(key, "%") {
			return "", ErrURL
		}
		k := strings.NewReplacer("_", "", "-", "", ".", "").Replace(strings.ToLower(key))
		switch k {
		case "token", "accesstoken", "refreshtoken", "apikey", "password", "passwd", "authorization", "auth", "sessionid", "signature", "xamzcredential", "xamzsignature", "xamzsecuritytoken", "xgoogsignature", "sig":
			return "", ErrURL
		}
	}
	host := strings.ToLower(u.Hostname())
	if strings.HasSuffix(host, "..") || strings.Contains(host, "%") {
		return "", ErrURL
	}
	if strings.HasSuffix(host, ".") {
		host = strings.TrimSuffix(host, ".")
	}
	if host == "" {
		return "", ErrURL
	}
	port := u.Port()
	if u.Scheme == "http" && port == "80" || u.Scheme == "https" && port == "443" {
		port = ""
	}
	if port != "" {
		u.Host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		u.Host = "[" + host + "]"
	} else {
		u.Host = host
	}
	u.Fragment = ""
	u.RawFragment = ""
	if u.Path == "" {
		u.Path = "/"
	}
	return u.String(), nil
}
func origin(raw string) string {
	u, _ := url.Parse(raw)
	if u == nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}
func domain(host string) string {
	if _, err := netip.ParseAddr(host); err == nil {
		return host
	}
	d, err := publicsuffix.EffectiveTLDPlusOne(host)
	if err != nil {
		return host
	}
	return d
}

type scope struct {
	root         *url.URL
	mode, domain string
}

func makeScope(raw, mode string) (scope, error) {
	n, e := Normalize(raw)
	if e != nil {
		return scope{}, e
	}
	u, _ := url.Parse(n)
	if mode == "" {
		mode = "domain"
	}
	if mode != "domain" && mode != "subtree" && mode != "unrestricted" {
		return scope{}, errors.New("invalid crawl scope")
	}
	return scope{u, mode, domain(u.Hostname())}, nil
}
func (s scope) allows(raw string) bool {
	u, e := url.Parse(raw)
	if e != nil || u.Hostname() == "" {
		return false
	}
	switch s.mode {
	case "unrestricted":
		return true
	case "domain":
		return domain(u.Hostname()) == s.domain
	case "subtree":
		if u.Scheme != s.root.Scheme || u.Host != s.root.Host {
			return false
		}
		// Escaped separators and dot segments must never escape the subtree.
		p := u.Path
		if strings.Contains(p, "\\") || strings.Contains(p, "/../") || strings.HasSuffix(p, "/..") || strings.Contains(p, "/./") {
			return false
		}
		base := strings.TrimRight(s.root.Path, "/")
		return base == "" || p == base || strings.HasPrefix(p, base+"/")
	}
	return false
}
func resolve(base, ref string) (string, error) {
	b, e := url.Parse(base)
	if e != nil {
		return "", ErrURL
	}
	r, e := url.Parse(strings.TrimSpace(ref))
	if e != nil {
		return "", ErrURL
	}
	return Normalize(b.ResolveReference(r).String())
}

func domainHostname(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return domain(u.Hostname())
}
