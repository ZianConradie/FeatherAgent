package extract

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

// HTMLDocument is the parsed HTML tree plus document metadata.
type HTMLDocument struct {
	Root        *html.Node
	BaseURL     string
	Title       string
	Author      string
	PublishedAt string
	Lang        string
	Meta        map[string]string
}

// HTMLParser parses HTML and XHTML documents with the HTML5 parser.
type HTMLParser struct{}

// Formats implements FormatParser.
func (HTMLParser) Formats() []string { return []string{InputHTML} }

// Parse implements FormatParser.
func (HTMLParser) Parse(ctx context.Context, input ParseInput) (*Parsed, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	text, err := decodeSourceText(input.Body, input.MediaType)
	if err != nil {
		return nil, err
	}
	root, err := html.Parse(strings.NewReader(text))
	if err != nil {
		return nil, fmt.Errorf("%w: HTML: %v", ErrParse, err)
	}
	base := input.FinalURL
	if base == "" {
		base = input.SourceURL
	}
	doc := &HTMLDocument{Root: root, BaseURL: base, Meta: map[string]string{}}
	extractHTMLMetadata(doc)
	if baseAttr := doc.Meta["base_href"]; baseAttr != "" {
		if resolved, err := resolveURL(base, baseAttr); err == nil {
			doc.BaseURL = resolved
		}
	}
	return &Parsed{
		Format:       InputHTML,
		HTML:         doc,
		Title:        doc.Title,
		Author:       doc.Author,
		PublishedAt:  doc.PublishedAt,
		Metadata:     doc.Meta,
		OriginalSize: len(input.Body),
	}, nil
}

// decodeSourceText converts source bytes to UTF-8 using the HTML encoding
// sniffer (BOM, Content-Type charset, meta charset) and bounded expansion.
func decodeSourceText(data []byte, contentType string) (string, error) {
	reader, err := charset.NewReader(bytes.NewReader(data), contentType)
	if err != nil {
		return strings.ToValidUTF8(string(data), "\uFFFD"), nil
	}
	limit := int64(len(data))*4 + 4096
	if limit > 64<<20 {
		limit = 64 << 20
	}
	out, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return "", fmt.Errorf("%w: decoding source text: %v", ErrParse, err)
	}
	if int64(len(out)) > limit {
		return "", fmt.Errorf("%w: decoded text exceeds %d bytes", ErrParse, limit)
	}
	return strings.ToValidUTF8(string(out), "\uFFFD"), nil
}

func extractHTMLMetadata(doc *HTMLDocument) {
	var titleTag string
	var firstH1 string
	var firstTime string
	var ldJSON []string
	stack := []*html.Node{doc.Root}
	for len(stack) > 0 {
		node := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if node.Type == html.ElementNode {
			name := strings.ToLower(node.Data)
			switch name {
			case "html":
				if lang := attrValue(node, "lang"); lang != "" {
					doc.Lang = strings.TrimSpace(lang)
				}
			case "base":
				if href := attrValue(node, "href"); href != "" && doc.Meta["base_href"] == "" {
					doc.Meta["base_href"] = href
				}
			case "title":
				if titleTag == "" {
					titleTag = collapseWhitespace(iterativeText(node))
				}
			case "h1":
				if firstH1 == "" {
					firstH1 = collapseWhitespace(iterativeText(node))
				}
			case "meta":
				key := strings.ToLower(strings.TrimSpace(attrValue(node, "name")))
				if key == "" {
					key = strings.ToLower(strings.TrimSpace(attrValue(node, "property")))
				}
				if key == "" {
					key = strings.ToLower(strings.TrimSpace(attrValue(node, "itemprop")))
				}
				if key == "" {
					key = strings.ToLower(strings.TrimSpace(attrValue(node, "http-equiv")))
				}
				content := strings.TrimSpace(attrValue(node, "content"))
				if key != "" && content != "" {
					if _, exists := doc.Meta[key]; !exists {
						doc.Meta[key] = content
					}
				}
			case "time":
				if firstTime == "" {
					if value := strings.TrimSpace(attrValue(node, "datetime")); value != "" {
						firstTime = value
					} else if text := collapseWhitespace(iterativeText(node)); text != "" {
						firstTime = text
					}
				}
			case "script":
				typ := strings.ToLower(strings.TrimSpace(attrValue(node, "type")))
				if typ == "application/ld+json" && len(ldJSON) < 8 {
					text := strings.TrimSpace(iterativeText(node))
					if text != "" && len(text) <= 512<<10 {
						ldJSON = append(ldJSON, text)
					}
				}
			}
		}
		for child := node.LastChild; child != nil; child = child.PrevSibling {
			stack = append(stack, child)
		}
	}

	title := firstNonEmpty(
		doc.Meta["og:title"],
		doc.Meta["twitter:title"],
		titleTag,
		firstH1,
	)
	author := firstNonEmpty(
		doc.Meta["author"],
		doc.Meta["article:author"],
		doc.Meta["og:article:author"],
		doc.Meta["parsely-author"],
	)
	published := firstNonEmpty(
		doc.Meta["article:published_time"],
		doc.Meta["og:published_time"],
		doc.Meta["datepublished"],
		doc.Meta["date"],
		doc.Meta["pubdate"],
		doc.Meta["publish-date"],
		firstTime,
	)

	for _, raw := range ldJSON {
		if ldTitle, ldAuthor, ldDate := parseJSONLDMetadata(raw); ldTitle != "" || ldAuthor != "" || ldDate != "" {
			if title == "" {
				title = ldTitle
			}
			if author == "" {
				author = ldAuthor
			}
			if published == "" {
				published = ldDate
			}
		}
	}
	doc.Title = collapseWhitespace(title)
	doc.Author = collapseWhitespace(author)
	doc.PublishedAt = strings.TrimSpace(published)
}

func parseJSONLDMetadata(raw string) (title, author, published string) {
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return "", "", ""
	}
	var visit func(any, int)
	visit = func(v any, depth int) {
		if depth > 8 {
			return
		}
		switch typed := v.(type) {
		case map[string]any:
			if title == "" {
				if s, ok := typed["headline"].(string); ok && strings.TrimSpace(s) != "" {
					title = s
				} else if s, ok := typed["name"].(string); ok && strings.TrimSpace(s) != "" {
					title = s
				}
			}
			if author == "" {
				switch a := typed["author"].(type) {
				case string:
					author = a
				case map[string]any:
					if s, ok := a["name"].(string); ok {
						author = s
					}
				case []any:
					for _, item := range a {
						if m, ok := item.(map[string]any); ok {
							if s, ok := m["name"].(string); ok {
								author = s
								break
							}
						} else if s, ok := item.(string); ok {
							author = s
							break
						}
					}
				}
			}
			if published == "" {
				for _, key := range []string{"datePublished", "dateCreated", "uploadDate"} {
					if s, ok := typed[key].(string); ok && strings.TrimSpace(s) != "" {
						published = s
						break
					}
				}
			}
			for _, key := range []string{"@graph", "mainEntity", "mainEntityOfPage"} {
				if child, ok := typed[key]; ok {
					visit(child, depth+1)
				}
			}
		case []any:
			for _, item := range typed {
				visit(item, depth+1)
			}
		}
	}
	visit(value, 0)
	return strings.TrimSpace(title), strings.TrimSpace(author), strings.TrimSpace(published)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func attrValue(node *html.Node, key string) string {
	for _, attr := range node.Attr {
		if strings.EqualFold(attr.Key, key) {
			return attr.Val
		}
	}
	return ""
}

func hasAttr(node *html.Node, key string) bool {
	for _, attr := range node.Attr {
		if strings.EqualFold(attr.Key, key) {
			return true
		}
	}
	return false
}

func iterativeText(root *html.Node) string {
	var b strings.Builder
	stack := []*html.Node{root}
	for len(stack) > 0 {
		node := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if node.Type == html.TextNode {
			b.WriteString(node.Data)
		}
		for child := node.LastChild; child != nil; child = child.PrevSibling {
			if child.Type == html.ElementNode {
				switch strings.ToLower(child.Data) {
				case "script", "style", "noscript", "template":
					continue
				}
			}
			stack = append(stack, child)
		}
	}
	return b.String()
}

func collapseWhitespace(value string) string {
	var b strings.Builder
	b.Grow(len(value))
	spacePending := false
	for _, r := range value {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\f' || r == '\v' || r == '\u00a0' {
			spacePending = true
			continue
		}
		if spacePending && b.Len() > 0 {
			b.WriteByte(' ')
		}
		spacePending = false
		b.WriteRune(r)
	}
	return b.String()
}

func resolveURL(base, reference string) (string, error) {
	reference = strings.TrimSpace(reference)
	if reference == "" {
		return "", nil
	}
	ref, err := url.Parse(reference)
	if err != nil {
		return "", err
	}
	if ref.Scheme == "javascript" || ref.Scheme == "data" && strings.HasPrefix(strings.ToLower(reference), "data:image") {
		// Data images are kept only for image rendering metadata; scripts are
		// never preserved as links.
		if ref.Scheme == "javascript" {
			return "", nil
		}
	}
	if ref.Scheme != "" {
		if ref.Scheme != "http" && ref.Scheme != "https" && ref.Scheme != "mailto" {
			return "", nil
		}
		return ref.String(), nil
	}
	baseURL, err := url.Parse(base)
	if err != nil {
		return reference, nil
	}
	return baseURL.ResolveReference(ref).String(), nil
}
