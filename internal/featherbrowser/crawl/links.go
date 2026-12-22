package crawl

import (
	"bytes"
	"encoding/xml"
	"io"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

type linkSet struct {
	links             []string
	labels            map[string]string
	canonical         string
	truncated         bool
	noindex, nofollow bool
}

func directives(s string) (bool, bool) {
	var noindex, nofollow bool
	for _, v := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\t' }) {
		if v == "none" || v == "noindex" {
			noindex = true
		}
		if v == "none" || v == "nofollow" {
			nofollow = true
		}
	}
	return noindex, nofollow
}
func linksFrom(base string, body []byte, header string, contentType ...string) linkSet {
	ni, nf := directives(header)
	out := linkSet{noindex: ni, nofollow: nf, labels: map[string]string{}}
	active := ""
	typ := "text/html; charset=utf-8"
	if len(contentType) > 0 {
		typ = contentType[0]
	}
	reader, err := charset.NewReader(bytes.NewReader(body), typ)
	if err != nil {
		out.truncated = true
		return out
	}
	limited := &io.LimitedReader{R: reader, N: (8 << 20) + 1}
	z := html.NewTokenizer(limited)
	currentBase := base
	baseSeen := false
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			break
		}
		if tt == html.TextToken && active != "" {
			if len(out.labels[active]) < 512 {
				v := strings.TrimSpace(string(z.Text()))
				if len(v) > 512 {
					v = v[:512]
				}
				out.labels[active] += " " + v
			}
			continue
		}
		if tt == html.EndTagToken {
			name, _ := z.TagName()
			if string(name) == "a" {
				active = ""
			}
			continue
		}
		if tt != html.StartTagToken && tt != html.SelfClosingTagToken {
			continue
		}
		name, more := z.TagName()
		tag := string(name)
		if tag == "a" {
			active = ""
		}
		attrs := map[string]string{}
		for more {
			k, v, m := z.TagAttr()
			attrs[string(k)] = string(v)
			more = m
		}
		switch tag {
		case "base":
			if !baseSeen {
				if n, e := resolve(base, attrs["href"]); e == nil {
					currentBase = n
					baseSeen = true
				}
			}
		case "meta":
			if strings.EqualFold(attrs["name"], "robots") || strings.EqualFold(attrs["name"], Agent) {
				a, b := directives(attrs["content"])
				out.noindex = out.noindex || a
				out.nofollow = out.nofollow || b
			}
		case "a", "area", "link":
			rel := strings.Fields(strings.ToLower(attrs["rel"]))
			nofollow, canonical := false, false
			for _, r := range rel {
				nofollow = nofollow || r == "nofollow" || r == "sponsored" || r == "ugc"
				canonical = canonical || r == "canonical"
			}
			ref := attrs["href"]
			if ref == "" {
				continue
			}
			n, e := resolve(currentBase, ref)
			if e != nil {
				continue
			}
			if tag == "link" && canonical {
				if origin(n) == origin(base) {
					out.canonical = n
				}
				continue
			}
			if (tag == "a" || tag == "area") && !nofollow && len(out.links) >= 2000 {
				out.truncated = true
			}
			if (tag == "a" || tag == "area") && !nofollow && len(out.links) < 2000 {
				out.links = append(out.links, n)
				if tag == "a" {
					active = n
				}
			}
		}
	}
	if limited.N == 0 {
		out.truncated = true
	}
	if out.nofollow {
		out.links = nil
	}
	return out
}

// parseSitemap accepts only sitemap protocol urlsets and indexes, with bounded
// locations and no DTDs or external entities.
func parseSitemap(body []byte, limit int) (locations []string, index bool, err error) {
	d := xml.NewDecoder(bytes.NewReader(body))
	depth := 0
	root := ""
	parent := ""
	for {
		t, e := d.Token()
		if e == io.EOF {
			break
		}
		if e != nil {
			return nil, false, e
		}
		switch v := t.(type) {
		case xml.Directive:
			return nil, false, ErrURL
		case xml.StartElement:
			depth++
			if depth > 32 {
				return nil, false, ErrBudget
			}
			if depth == 1 {
				root = v.Name.Local
				if root != "urlset" && root != "sitemapindex" {
					return nil, false, ErrURL
				}
				index = root == "sitemapindex"
			}
			if depth == 2 {
				parent = v.Name.Local
			}
			if depth == 3 && v.Name.Local == "loc" && (root == "urlset" && parent == "url" || root == "sitemapindex" && parent == "sitemap") {
				var loc string
				if e = d.DecodeElement(&loc, &v); e != nil {
					return nil, false, e
				}
				depth--
				if len(locations) >= limit {
					return locations, index, nil
				}
				if len(loc) <= 8192 {
					locations = append(locations, strings.TrimSpace(loc))
				}
			}
		case xml.EndElement:
			depth--
		}
	}
	if root == "" {
		return nil, false, ErrURL
	}
	return locations, index, nil
}
