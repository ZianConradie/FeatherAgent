package extract

import (
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"strings"
	"unicode/utf8"
)

func runeLen(value string) int {
	return utf8.RuneCountInString(value)
}

func truncateRunes(value string, max int) string {
	if max <= 0 {
		return ""
	}
	if utf8.RuneCountInString(value) <= max {
		return value
	}
	count := 0
	for index := range value {
		if count == max {
			return value[:index]
		}
		count++
	}
	return value
}

func takeRunes(value string, max int) (prefix, remainder string) {
	if max <= 0 {
		return "", value
	}
	if utf8.RuneCountInString(value) <= max {
		return value, ""
	}
	count := 0
	for index := range value {
		if count == max {
			return value[:index], value[index:]
		}
		count++
	}
	return value, ""
}

func decodeRune(value string) (rune, int) {
	if value == "" {
		return 0, 0
	}
	return utf8.DecodeRuneInString(value)
}

func blockRuneCount(block Block) int {
	total := runeLen(block.Text) + runeLen(block.Alt) + runeLen(block.Title) + runeLen(block.URL)
	for _, item := range block.Items {
		total += listItemRuneCount(item)
	}
	for _, row := range block.Rows {
		for _, cell := range row {
			total += runeLen(cell)
		}
	}
	return total
}

func listItemRuneCount(item ListItem) int {
	total := runeLen(item.Text)
	for _, child := range item.Children {
		total += listItemRuneCount(child)
	}
	return total
}

func sectionRuneCount(blocks []Block) int {
	total := 0
	for _, block := range blocks {
		total += blockRuneCount(block)
	}
	return total
}

func blockSearchText(block Block) string {
	var b strings.Builder
	b.WriteString(block.Text)
	b.WriteByte('\n')
	b.WriteString(block.Alt)
	b.WriteByte('\n')
	b.WriteString(block.Title)
	b.WriteByte('\n')
	b.WriteString(block.URL)
	b.WriteByte('\n')
	var writeItems func([]ListItem)
	writeItems = func(items []ListItem) {
		for _, item := range items {
			b.WriteString(item.Text)
			b.WriteByte('\n')
			writeItems(item.Children)
		}
	}
	writeItems(block.Items)
	for _, row := range block.Rows {
		for _, cell := range row {
			b.WriteString(cell)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func hashShort(value string, length int) string {
	sum := sha256.Sum256([]byte(value))
	encoded := hex.EncodeToString(sum[:])
	if length > len(encoded) {
		length = len(encoded)
	}
	return encoded[:length]
}

// normalizeDocumentURL produces a stable canonical key for document IDs
// without changing the provenance URL returned to callers.
func normalizeDocumentURL(raw string) string {
	raw = strings.TrimSpace(raw)
	parsed, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	parsed.Scheme = strings.ToLower(parsed.Scheme)
	parsed.Host = strings.ToLower(parsed.Host)
	parsed.Fragment = ""
	if parsed.Path == "" && parsed.Host != "" {
		parsed.Path = "/"
	}
	return parsed.String()
}

// DocumentID returns the stable identifier used by extraction for a URL.
func DocumentID(rawURL string) string { return documentID(rawURL) }
func documentID(rawURL string) string {
	return "doc_" + hashShort(normalizeDocumentURL(rawURL), 16)
}

func sectionID(title string, level, index int) string {
	return "sec_" + hashShort(title+"|"+itoa(level)+"|"+itoa(index), 10)
}

func revisionID(body []byte) string {
	sum := sha256.Sum256(body)
	return "rev_" + hex.EncodeToString(sum[:8])
}

// stripInlineMarkdown removes inline Markdown punctuation for section titles.
func stripInlineMarkdown(value string) string {
	return strings.TrimSpace(plainInline(value))
}
