package crawl

import (
	"bufio"
	"bytes"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const Agent = "FeatherBrowser"

type rule struct {
	allow   bool
	pattern string
}
type robots struct {
	rules    []rule
	sitemaps []string
	delay    time.Duration
	denied   bool
}
type group struct {
	agents   []string
	rules    []rule
	delay    time.Duration
	hasRules bool
	blocked  bool
}

// parseRobots selects the most specific matching user-agent groups. Rules
// without a path are ignored. Unknown directives do not terminate a group.
func parseRobots(data []byte) robots {
	var groups []group
	var current *group
	var maps []string
	count := 0
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 4096), 512<<10)
	for scanner.Scan() {
		line := strings.TrimSpace(strings.TrimPrefix(scanner.Text(), "\ufeff"))
		line = strings.SplitN(line, "#", 2)[0]
		kv := strings.SplitN(line, ":", 2)
		if len(kv) != 2 {
			continue
		}
		key, val := strings.ToLower(strings.TrimSpace(kv[0])), strings.TrimSpace(kv[1])
		if key == "sitemap" {
			if val != "" && len(maps) < 256 {
				maps = append(maps, val)
			}
			continue
		}
		if key == "user-agent" {
			if current == nil || current.hasRules {
				if len(groups) >= 10000 {
					return robots{denied: true}
				}
				groups = append(groups, group{})
				current = &groups[len(groups)-1]
			}
			if val != "" {
				current.agents = append(current.agents, strings.ToLower(val))
			}
			continue
		}
		if current == nil {
			continue
		}
		switch key {
		case "allow", "disallow":
			current.hasRules = true
			if val != "" && strings.HasPrefix(val, "/") {
				count++
				if count > 10000 {
					return robots{denied: true}
				}
				current.rules = append(current.rules, rule{key == "allow", robotsPath(val)})
			}
		case "crawl-delay":
			current.hasRules = true
			v, e := strconv.ParseFloat(val, 64)
			if e == nil && v > 86400 {
				current.blocked = true
			}
			if e == nil && v >= 0 && v <= 86400 {
				current.delay = time.Duration(v * float64(time.Second))
			}
		}
	}
	if scanner.Err() != nil {
		return robots{denied: true}
	}
	best := -1
	out := robots{sitemaps: maps}
	for _, g := range groups {
		score := -1
		for _, a := range g.agents {
			if a == "*" {
				score = max(score, 0)
			} else if strings.Contains(strings.ToLower(Agent), a) {
				score = max(score, len(a))
			}
		}
		if score < 0 || score < best {
			continue
		}
		if score > best {
			out.rules = nil
			out.delay = 0
			out.denied = false
			best = score
		}
		out.rules = append(out.rules, g.rules...)
		out.delay = max(out.delay, g.delay)
		out.denied = out.denied || g.blocked
	}
	return out
}
func (r robots) allows(raw string) bool {
	if r.denied {
		return false
	}
	u, e := url.Parse(raw)
	if e != nil {
		return false
	}
	p := u.EscapedPath()
	if p == "" {
		p = "/"
	}
	if u.RawQuery != "" {
		p += "?" + u.RawQuery
	}
	p = robotsPath(p)
	best := -1
	allow := true
	for _, r := range r.rules {
		if globMatch(r.pattern, p) {
			n := len(strings.NewReplacer("*", "", "$", "").Replace(r.pattern))
			if n > best || n == best && r.allow {
				best = n
				allow = r.allow
			}
		}
	}
	return allow
}

// globMatch implements the robots '*' wildcard and terminal '$' anchor
// without regular expressions or exponential backtracking.
func globMatch(pattern, value string) bool {
	anchored := strings.HasSuffix(pattern, "$")
	if anchored {
		pattern = strings.TrimSuffix(pattern, "$")
	}
	parts := strings.Split(pattern, "*")
	if !strings.HasPrefix(value, parts[0]) {
		return false
	}
	pos := len(parts[0])
	for i := 1; i < len(parts); i++ {
		if anchored && i == len(parts)-1 {
			return strings.HasSuffix(value[pos:], parts[i])
		}
		n := strings.Index(value[pos:], parts[i])
		if n < 0 {
			return false
		}
		pos += n + len(parts[i])
	}
	if anchored {
		return pos == len(value)
	}
	return true
}

// Normalize percent-encoded unreserved octets for RFC 9309 matching.
func robotsPath(s string) string {
	const hex = "0123456789ABCDEF"
	val := func(c byte) int {
		switch {
		case c >= '0' && c <= '9':
			return int(c - '0')
		case c >= 'a' && c <= 'f':
			return int(c-'a') + 10
		case c >= 'A' && c <= 'F':
			return int(c-'A') + 10
		}
		return -1
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '%' && i+2 < len(s) {
			a, d := val(s[i+1]), val(s[i+2])
			if a >= 0 && d >= 0 {
				c = byte(a*16 + d)
				i += 2
				if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("-._~", rune(c))) {
					b.WriteByte('%')
					b.WriteByte(hex[c>>4])
					b.WriteByte(hex[c&15])
					continue
				}
				b.WriteByte(c)
				continue
			}
		}
		if c == '%' {
			b.WriteString("%25")
			continue
		}
		if c >= 128 {
			b.WriteByte('%')
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&15])
		} else {
			b.WriteByte(c)
		}
	}
	return b.String()
}
