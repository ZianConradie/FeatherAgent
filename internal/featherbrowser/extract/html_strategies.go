package extract

import (
	"context"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
)

var (
	articleClassPattern = regexp.MustCompile(`(?i)(^|[\s_-])(article|article-body|post-content|entry-content|entry|post-body|story|blog-post|main-content|content-body)([\s_-]|$)`)
	docsClassPattern    = regexp.MustCompile(`(?i)(^|[\s_-])(docs|documentation|markdown-body|doc-content|docs-content|api-docs|api-content|reference|manual|guide-content|prose)([\s_-]|$)`)
	forumClassPattern   = regexp.MustCompile(`(?i)(^|[\s_-])(post|posts|message|messages|topic|thread|forum|answer|question|discussion|comment-body|comment-content|post-content)([\s_-]|$)`)
	forumPostPattern    = regexp.MustCompile(`(?i)(^|[\s_-])(post|message|topic-post|answer|question|forum-post|discussion-post|comment)([\s_-]|$)`)
)

type htmlSignals struct {
	paragraphs       int
	longParagraphs   int
	headings         int
	codeBlocks       int
	tables           int
	lists            int
	links            int
	textChars        int
	linkChars        int
	articleClassHits int
	docsClassHits    int
	forumClassHits   int
	postCandidates   int
	times            int
	mainTags         int
	ogType           string
	urlPath          string
}

func analyzeHTML(parsed *Parsed) htmlSignals {
	signals := htmlSignals{}
	if parsed == nil || parsed.HTML == nil || parsed.HTML.Root == nil {
		return signals
	}
	if parsed.HTML.Meta != nil {
		signals.ogType = strings.ToLower(parsed.HTML.Meta["og:type"])
	}
	if base, err := url.Parse(parsed.HTML.BaseURL); err == nil {
		signals.urlPath = strings.ToLower(base.Path)
	}
	stack := []*html.Node{parsed.HTML.Root}
	for len(stack) > 0 {
		node := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if node.Type == html.ElementNode {
			tag := strings.ToLower(node.Data)
			classID := attrValue(node, "class") + " " + attrValue(node, "id")
			switch tag {
			case "p":
				signals.paragraphs++
				if len(strings.TrimSpace(iterativeText(node))) >= 80 {
					signals.longParagraphs++
				}
			case "h1", "h2", "h3", "h4", "h5", "h6":
				signals.headings++
			case "pre":
				signals.codeBlocks++
			case "table":
				signals.tables++
			case "ul", "ol":
				signals.lists++
			case "a":
				signals.links++
				signals.linkChars += len(iterativeText(node))
			case "time":
				signals.times++
			case "main":
				signals.mainTags++
			}
			if strings.EqualFold(attrValue(node, "role"), "main") {
				signals.mainTags++
			}
			if articleClassPattern.MatchString(classID) {
				signals.articleClassHits++
			}
			if docsClassPattern.MatchString(classID) {
				signals.docsClassHits++
			}
			if forumClassPattern.MatchString(classID) {
				signals.forumClassHits++
			}
			if isForumPostCandidate(node) {
				signals.postCandidates++
			}
		}
		for child := node.LastChild; child != nil; child = child.PrevSibling {
			stack = append(stack, child)
		}
	}
	text := iterativeText(parsed.HTML.Root)
	signals.textChars = runeLen(strings.TrimSpace(text))
	return signals
}

func isForumPostCandidate(node *html.Node) bool {
	if node == nil || node.Type != html.ElementNode {
		return false
	}
	if hasAttr(node, "data-post-id") || hasAttr(node, "data-post") {
		return true
	}
	classID := attrValue(node, "class") + " " + attrValue(node, "id")
	if forumPostPattern.MatchString(classID) {
		return true
	}
	if strings.EqualFold(attrValue(node, "itemprop"), "acceptedAnswer") || strings.EqualFold(attrValue(node, "itemprop"), "suggestedAnswer") {
		return true
	}
	return false
}

func (s htmlSignals) articleScore(parsed *Parsed) int {
	score := 0
	if s.ogType == "article" || strings.Contains(s.ogType, "article") {
		score += 3
	}
	if parsed != nil && parsed.HTML != nil && parsed.HTML.Root != nil && firstDescendantTag(parsed.HTML.Root, "article") != nil {
		score += 3
	}
	if s.articleClassHits > 0 {
		score += 2
	}
	if s.longParagraphs >= 2 {
		score += 3
	}
	if s.longParagraphs >= 4 {
		score += 2
	}
	if s.paragraphs >= 2 && s.headings >= 1 {
		score += 1
	}
	if s.textChars > 400 {
		score += 1
	}
	if s.textChars > 0 && s.linkChars*3 < s.textChars {
		score += 1
	}
	return score
}

func (s htmlSignals) docsScore() int {
	score := 0
	if s.docsClassHits > 0 {
		score += 2
	}
	if s.codeBlocks >= 1 {
		score += 2
	}
	if s.codeBlocks >= 3 {
		score += 2
	}
	if s.headings >= 4 {
		score += 2
	}
	if s.headings >= 8 {
		score += 1
	}
	if s.tables >= 1 {
		score += 1
	}
	if s.mainTags > 0 {
		score += 1
	}
	for _, marker := range []string{"/docs", "/doc/", "/documentation", "/reference", "/api/", "/manual", "/guide"} {
		if strings.Contains(s.urlPath, marker) {
			score += 2
			break
		}
	}
	if s.paragraphs >= 3 {
		score += 1
	}
	return score
}

func (s htmlSignals) forumScore() int {
	score := 0
	if s.forumClassHits >= 2 {
		score += 3
	} else if s.forumClassHits == 1 {
		score += 1
	}
	if s.postCandidates >= 2 {
		score += 4
	} else if s.postCandidates == 1 {
		score += 1
	}
	for _, marker := range []string{"/forum", "/topic", "/thread", "/question", "/discussion", "/questions/"} {
		if strings.Contains(s.urlPath, marker) {
			score += 2
			break
		}
	}
	if s.times >= 2 {
		score += 1
	}
	if s.paragraphs >= 2 {
		score += 1
	}
	return score
}

func findBody(root *html.Node) *html.Node {
	if root == nil {
		return nil
	}
	stack := []*html.Node{root}
	for len(stack) > 0 {
		node := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if node.Type == html.ElementNode && strings.EqualFold(node.Data, "body") {
			return node
		}
		for child := node.LastChild; child != nil; child = child.PrevSibling {
			stack = append(stack, child)
		}
	}
	return root
}

type containerCandidate struct {
	node  *html.Node
	score int
}

func findBestContainer(root *html.Node, tags map[string]bool, classPattern *regexp.Regexp) *html.Node {
	if root == nil {
		return nil
	}
	var best *containerCandidate
	stack := []*html.Node{root}
	for len(stack) > 0 {
		node := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if node.Type == html.ElementNode {
			tag := strings.ToLower(node.Data)
			if tag == "html" || tag == "body" {
				// body is the fallback, not a preferred content container.
			} else {
				classID := attrValue(node, "class") + " " + attrValue(node, "id")
				candidate := tags[tag] || strings.EqualFold(attrValue(node, "role"), "main") || (classPattern != nil && classPattern.MatchString(classID))
				if candidate {
					score := scoreContainer(node, tag, parsedClassMatch(classPattern, classID))
					if best == nil || score > best.score {
						best = &containerCandidate{node: node, score: score}
					}
				}
			}
		}
		for child := node.LastChild; child != nil; child = child.PrevSibling {
			stack = append(stack, child)
		}
	}
	if best == nil || best.score <= 0 {
		return findBody(root)
	}
	return best.node
}

func parsedClassMatch(pattern *regexp.Regexp, classID string) bool {
	return pattern != nil && classID != "" && pattern.MatchString(classID)
}

func scoreContainer(node *html.Node, tag string, classMatch bool) int {
	total, linked, paragraphs, headings, code, tables, lists := containerStats(node)
	if total == 0 {
		return 0
	}
	score := total - linked
	if score < 0 {
		score = 0
	}
	score += paragraphs*30 + headings*20 + code*40 + tables*30 + lists*10
	switch tag {
	case "article":
		score += 200
	case "main":
		score += 120
	}
	if strings.EqualFold(attrValue(node, "role"), "main") {
		score += 120
	}
	if classMatch {
		score += 80
	}
	return score
}

func containerStats(root *html.Node) (text, linked, paragraphs, headings, code, tables, lists int) {
	stack := []*html.Node{root}
	for len(stack) > 0 {
		node := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if node.Type == html.TextNode {
			text += runeLen(node.Data)
		}
		if node.Type == html.ElementNode {
			tag := strings.ToLower(node.Data)
			switch tag {
			case "p":
				paragraphs++
			case "h1", "h2", "h3", "h4", "h5", "h6":
				headings++
			case "pre":
				code++
			case "table":
				tables++
			case "ul", "ol":
				lists++
			case "a":
				linked += iterativeTextRuneCount(node)
			}
		}
		for child := node.LastChild; child != nil; child = child.PrevSibling {
			stack = append(stack, child)
		}
	}
	return
}

func extractionBlocksForContainer(ctx context.Context, container *html.Node, baseURL string, skipComments, includeComments bool) ([]Block, error) {
	return extractBlocksFromRoot(ctx, container, blockExtractOptions{
		BaseURL:         baseURL,
		SkipComments:    skipComments,
		IncludeComments: includeComments,
	})
}

func isDescendantOf(node, ancestor *html.Node) bool {
	if node == nil || ancestor == nil {
		return false
	}
	for parent := node.Parent; parent != nil; parent = parent.Parent {
		if parent == ancestor {
			return true
		}
	}
	return false
}

// appendExternalOverrides adds explicitly requested navigation and comment
// regions that live outside the primary content container.
func appendExternalOverrides(ctx context.Context, blocks []Block, parsed *Parsed, container *html.Node, options ExtractOptions) ([]Block, error) {
	if parsed == nil || parsed.HTML == nil || parsed.HTML.Root == nil {
		return blocks, nil
	}
	if !options.IncludeNavigation && !options.IncludeComments {
		return blocks, nil
	}
	root := parsed.HTML.Root
	stack := []*html.Node{root}
	for len(stack) > 0 {
		node := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if node.Type == html.ElementNode {
			if container != nil && (node == container || isDescendantOf(node, container)) {
				continue
			}
			tag := strings.ToLower(node.Data)
			navigation := tag == "nav" || strings.EqualFold(attrValue(node, "role"), "navigation") || isNavigationNoiseNode(node)
			comment := options.IncludeComments && isCommentNode(node)
			if (options.IncludeNavigation && navigation) || comment {
				part, err := extractionBlocksForContainer(ctx, node, parsed.HTML.BaseURL, !comment, options.IncludeComments)
				if err != nil {
					return nil, err
				}
				blocks = append(blocks, part...)
				continue
			}
		}
		for child := node.LastChild; child != nil; child = child.PrevSibling {
			stack = append(stack, child)
		}
	}
	return blocks, nil
}

func fallbackBody(ctx context.Context, parsed *Parsed, options ExtractOptions, skipComments bool) ([]Block, error) {
	body := findBody(parsed.HTML.Root)
	blocks, err := extractionBlocksForContainer(ctx, body, parsed.HTML.BaseURL, skipComments, options.IncludeComments)
	if err != nil {
		return nil, err
	}
	return blocks, nil
}

// ArticleStrategy implements readability-style primary article extraction.
type ArticleStrategy struct{}

func (ArticleStrategy) Name() string { return "article" }
func (ArticleStrategy) Score(parsed *Parsed) int {
	return analyzeHTML(parsed).articleScore(parsed)
}
func (s ArticleStrategy) Extract(ctx context.Context, parsed *Parsed, options ExtractOptions) ([]Block, error) {
	container := findBestContainer(parsed.HTML.Root, map[string]bool{"article": true, "main": true}, articleClassPattern)
	blocks, err := extractionBlocksForContainer(ctx, container, parsed.HTML.BaseURL, true, options.IncludeComments)
	if err != nil {
		return nil, err
	}
	if len(blocks) == 0 {
		return fallbackBody(ctx, parsed, options, true)
	}
	return appendExternalOverrides(ctx, blocks, parsed, container, options)
}

// DocsStrategy implements structural documentation extraction.
type DocsStrategy struct{}

func (DocsStrategy) Name() string { return "docs" }
func (DocsStrategy) Score(parsed *Parsed) int {
	return analyzeHTML(parsed).docsScore()
}
func (s DocsStrategy) Extract(ctx context.Context, parsed *Parsed, options ExtractOptions) ([]Block, error) {
	container := findBestContainer(parsed.HTML.Root, map[string]bool{"main": true, "article": true}, docsClassPattern)
	blocks, err := extractionBlocksForContainer(ctx, container, parsed.HTML.BaseURL, true, options.IncludeComments)
	if err != nil {
		return nil, err
	}
	if len(blocks) == 0 {
		return fallbackBody(ctx, parsed, options, true)
	}
	return appendExternalOverrides(ctx, blocks, parsed, container, options)
}

// ForumStrategy implements thread/post extraction preserving posts and replies.
type ForumStrategy struct{}

func (ForumStrategy) Name() string { return "forum" }
func (ForumStrategy) Score(parsed *Parsed) int {
	return analyzeHTML(parsed).forumScore()
}
func (s ForumStrategy) Extract(ctx context.Context, parsed *Parsed, options ExtractOptions) ([]Block, error) {
	var containers []*html.Node
	stack := []*html.Node{parsed.HTML.Root}
	for len(stack) > 0 {
		node := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if node.Type == html.ElementNode {
			if isForumPostCandidate(node) && !hasForumPostAncestor(node) {
				containers = append(containers, node)
			} else if strings.EqualFold(node.Data, "article") && !hasForumPostAncestor(node) && len(containers) > 0 {
				// Articles following already-identified posts are likely replies.
				containers = append(containers, node)
			}
		}
		for child := node.LastChild; child != nil; child = child.PrevSibling {
			stack = append(stack, child)
		}
	}
	var blocks []Block
	if len(containers) > 0 {
		for _, container := range containers {
			part, err := extractionBlocksForContainer(ctx, container, parsed.HTML.BaseURL, false, true)
			if err != nil {
				return nil, err
			}
			blocks = append(blocks, part...)
		}
	} else {
		main := findBestContainer(parsed.HTML.Root, map[string]bool{"main": true, "article": true}, forumClassPattern)
		var err error
		blocks, err = extractionBlocksForContainer(ctx, main, parsed.HTML.BaseURL, false, true)
		if err != nil {
			return nil, err
		}
	}
	if len(blocks) == 0 {
		return fallbackBody(ctx, parsed, options, false)
	}
	if options.IncludeNavigation || options.IncludeComments {
		var err error
		blocks, err = appendExternalOverrides(ctx, blocks, parsed, nil, options)
		if err != nil {
			return nil, err
		}
	}
	return blocks, nil
}

func hasForumPostAncestor(node *html.Node) bool {
	for parent := node.Parent; parent != nil; parent = parent.Parent {
		if isForumPostCandidate(parent) {
			return true
		}
	}
	return false
}

// FullStrategy keeps every meaningful content block in the cleaned document.
type FullStrategy struct{}

func (FullStrategy) Name() string { return "full" }
func (FullStrategy) Score(parsed *Parsed) int {
	return 0
}
func (s FullStrategy) Extract(ctx context.Context, parsed *Parsed, options ExtractOptions) ([]Block, error) {
	body := findBody(parsed.HTML.Root)
	return extractionBlocksForContainer(ctx, body, parsed.HTML.BaseURL, true, options.IncludeComments)
}

// GenericStrategy is the deterministic fallback extraction strategy.
type GenericStrategy struct{}

func (GenericStrategy) Name() string { return "generic" }
func (GenericStrategy) Score(parsed *Parsed) int {
	return 1
}
func (s GenericStrategy) Extract(ctx context.Context, parsed *Parsed, options ExtractOptions) ([]Block, error) {
	container := findBestContainer(parsed.HTML.Root, map[string]bool{"main": true, "article": true}, articleClassPattern)
	blocks, err := extractionBlocksForContainer(ctx, container, parsed.HTML.BaseURL, true, options.IncludeComments)
	if err != nil {
		return nil, err
	}
	if len(blocks) == 0 {
		return fallbackBody(ctx, parsed, options, true)
	}
	return appendExternalOverrides(ctx, blocks, parsed, container, options)
}

// Count the same text as iterativeText without constructing a string for each
// link. Invalid UTF-8 can span node boundaries, so use the concatenating path
// in that uncommon case to preserve its exact rune count.
func iterativeTextRuneCount(root *html.Node) int {
	var local [32]*html.Node
	stack := append(local[:0], root)
	total := 0
	for len(stack) > 0 {
		node := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if node.Type == html.TextNode {
			if !utf8.ValidString(node.Data) {
				return runeLen(iterativeText(root))
			}
			total += runeLen(node.Data)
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
	return total
}
