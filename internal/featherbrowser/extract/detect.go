package extract

import (
	"bytes"
	"mime"
	"net/url"
	"path"
	"strings"

	"github.com/featheragent/featheragent/internal/featherbrowser/security"
)

// detectFormat determines the input document format from content type, URL
// extension and bounded magic/content sniffing.
func detectFormat(input ParseInput) string {
	mediaType, _, err := mime.ParseMediaType(input.MediaType)
	if err != nil {
		mediaType = strings.ToLower(strings.TrimSpace(strings.Split(input.MediaType, ";")[0]))
	}
	mediaType = strings.ToLower(mediaType)
	ext := strings.ToLower(path.Ext(urlPath(input.FinalURL)))
	if ext == "" {
		ext = strings.ToLower(path.Ext(urlPath(input.SourceURL)))
	}

	switch mediaType {
	case "text/html", "application/xhtml+xml":
		return InputHTML
	case "text/markdown", "text/x-markdown":
		return InputMarkdown
	case "text/plain":
		if ext == ".md" || ext == ".markdown" {
			return InputMarkdown
		}
		return InputText
	case "application/json", "text/json":
		return InputJSON
	case "text/csv", "application/csv":
		return InputCSV
	case "application/xml", "text/xml":
		return InputXML
	case "application/pdf", "application/x-pdf":
		return InputPDF
	case "application/vnd.openxmlformats-officedocument.wordprocessingml.document":
		return InputDOCX
	case "application/vnd.openxmlformats-officedocument.presentationml.presentation":
		return InputPPTX
	}
	if strings.HasSuffix(mediaType, "+json") {
		return InputJSON
	}
	if strings.HasSuffix(mediaType, "+xml") {
		return InputXML
	}

	switch ext {
	case ".html", ".htm", ".xhtml":
		return InputHTML
	case ".md", ".markdown", ".mdown":
		return InputMarkdown
	case ".txt", ".text", ".log":
		return InputText
	case ".json", ".geojson":
		return InputJSON
	case ".xml", ".rss", ".atom", ".svg":
		if ext == ".svg" {
			return InputXML
		}
		return InputXML
	case ".csv", ".tsv":
		return InputCSV
	case ".pdf":
		return InputPDF
	case ".docx":
		return InputDOCX
	case ".pptx":
		return InputPPTX
	}

	body := input.Body
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) >= 5 && bytes.EqualFold(trimmed[:5], []byte("%PDF-")) {
		return InputPDF
	}
	if len(trimmed) >= 2 && trimmed[0] == 'P' && trimmed[1] == 'K' {
		return sniffZipFormat(body)
	}
	lowerPrefix := strings.ToLower(string(trimmed[:minInt(len(trimmed), 512)]))
	switch {
	case strings.HasPrefix(lowerPrefix, "<!doctype html"), strings.HasPrefix(lowerPrefix, "<html"):
		return InputHTML
	case strings.HasPrefix(lowerPrefix, "<?xml"):
		if strings.Contains(lowerPrefix, "<rss") || strings.Contains(lowerPrefix, "<feed") || strings.Contains(lowerPrefix, "<urlset") || strings.Contains(lowerPrefix, "<sitemapindex") {
			return InputXML
		}
		return InputXML
	case strings.HasPrefix(lowerPrefix, "# ") || strings.Contains(lowerPrefix, "\n## "):
		return InputMarkdown
	case strings.HasPrefix(strings.TrimSpace(lowerPrefix), "{"), strings.HasPrefix(strings.TrimSpace(lowerPrefix), "["):
		return InputJSON
	}
	if mediaType == "" || mediaType == "application/octet-stream" {
		if bytes.IndexByte(trimmed, 0) >= 0 {
			return "binary"
		}
		if looksLikeHTML(trimmed) {
			return InputHTML
		}
		if looksLikeCSV(trimmed) {
			return InputCSV
		}
		return InputText
	}
	if bytes.IndexByte(trimmed, 0) >= 0 {
		return "binary"
	}
	return InputText
}

func urlPath(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	return u.Path
}

func looksLikeHTML(body []byte) bool {
	lower := strings.ToLower(string(body[:minInt(len(body), 1024)]))
	return strings.Contains(lower, "<html") || strings.Contains(lower, "<body") || strings.Contains(lower, "<article") || strings.Contains(lower, "<div") || strings.Contains(lower, "<p>")
}

func looksLikeCSV(body []byte) bool {
	lines := bytes.SplitN(body, []byte("\n"), 4)
	if len(lines) < 2 {
		return false
	}
	first := string(lines[0])
	second := string(lines[1])
	if strings.Count(first, ",") == 0 || strings.Count(second, ",") == 0 {
		return false
	}
	return strings.Count(first, ",") == strings.Count(second, ",")
}

func (Pipeline) validateFetchURL(raw string) error {
	if strings.TrimSpace(raw) == "" {
		return ErrInvalidRequest
	}
	_, err := security.ValidateURL(raw)
	return err
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
