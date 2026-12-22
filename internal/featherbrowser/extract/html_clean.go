package extract

import (
	"context"
	"regexp"
	"strings"

	"golang.org/x/net/html"
)

var noiseAttributePattern = regexp.MustCompile(`(?i)(^|[\s_-])(ad|ads|advert|advertisement|advertising|adsbygoogle|sponsor|sponsored|cookie|cookies|consent|gdpr|newsletter|subscribe|popup|modal|overlay|share|sharing|social|sidebar|navbar|nav|navigation|menu|breadcrumb|breadcrumbs|footer|site-footer|related|signature|post-signature|respond|disqus)([\s_-]|$)`)

var commentAttributePattern = regexp.MustCompile(`(?i)(^|[\s_-])(comment|comments|comment-list|commentlist|disqus|respond|replies)([\s_-]|$)`)

var navigationAttributePattern = regexp.MustCompile(`(?i)(^|[\s_-])(nav|navbar|navigation|menu|submenu|breadcrumb|breadcrumbs|toc)([\s_-]|$)`)

var nonNavigationNoisePattern = regexp.MustCompile(`(?i)(^|[\s_-])(ad|ads|advert|advertisement|advertising|adsbygoogle|sponsor|sponsored|cookie|cookies|consent|gdpr|newsletter|subscribe|popup|modal|overlay|share|sharing|social|sidebar|footer|site-footer|related|signature|post-signature|disqus)([\s_-]|$)`)

func cleanHTML(ctx context.Context, root *html.Node, options CleanOptions) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	preserved := preservedIncludedPaths(root, options)
	stack := []*html.Node{root}
	visited := 0
	for len(stack) > 0 {
		visited++
		if visited&1023 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		node := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if node.Type == html.ElementNode && shouldRemoveHTMLNode(node, options) {
			if preserved[node] && !matchesIncludedNode(node, options) {
				// Keep only child paths leading to explicitly requested
				// navigation/comments; discard sibling noise.
				for child := node.FirstChild; child != nil; {
					next := child.NextSibling
					if !preserved[child] {
						removeNode(child)
					}
					child = next
				}
				for child := node.LastChild; child != nil; child = child.PrevSibling {
					if preserved[child] {
						stack = append(stack, child)
					}
				}
				continue
			}
			removeNode(node)
			continue
		}
		for child := node.LastChild; child != nil; child = child.PrevSibling {
			stack = append(stack, child)
		}
	}
	return nil
}

func matchesIncludedNode(node *html.Node, options CleanOptions) bool {
	if node == nil || node.Type != html.ElementNode {
		return false
	}
	tag := strings.ToLower(node.Data)
	role := strings.ToLower(strings.TrimSpace(attrValue(node, "role")))
	if options.IncludeNavigation && (tag == "nav" || role == "navigation" || isNavigationNoiseNode(node)) {
		return true
	}
	if options.IncludeComments && isCommentNode(node) {
		return true
	}
	return false
}

func preservedIncludedPaths(root *html.Node, options CleanOptions) map[*html.Node]bool {
	preserved := map[*html.Node]bool{}
	if root == nil || (!options.IncludeNavigation && !options.IncludeComments) {
		return preserved
	}
	order := make([]*html.Node, 0, 64)
	stack := []*html.Node{root}
	for len(stack) > 0 {
		node := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		order = append(order, node)
		for child := node.LastChild; child != nil; child = child.PrevSibling {
			stack = append(stack, child)
		}
	}
	contains := map[*html.Node]bool{}
	for index := len(order) - 1; index >= 0; index-- {
		node := order[index]
		if matchesIncludedNode(node, options) {
			contains[node] = true
		}
		if contains[node] {
			preserved[node] = true
			if node.Parent != nil {
				contains[node.Parent] = true
			}
		}
	}
	return preserved
}

func shouldRemoveHTMLNode(node *html.Node, options CleanOptions) bool {
	tag := strings.ToLower(node.Data)
	switch tag {
	case "script", "style", "noscript", "template", "iframe", "svg", "canvas",
		"object", "embed", "audio", "video", "source", "track":
		return true
	case "input":
		if strings.EqualFold(attrValue(node, "type"), "hidden") {
			return true
		}
	case "nav":
		if !options.IncludeNavigation {
			return true
		}
	case "footer":
		if !hasContentAncestor(node) {
			return true
		}
	case "header":
		if !hasContentAncestor(node) {
			return true
		}
	case "aside":
		if !hasContentAncestor(node) || strings.EqualFold(attrValue(node, "role"), "complementary") {
			return true
		}
	}
	if isHiddenNode(node) {
		return true
	}
	if matchesIncludedNode(node, options) {
		return false
	}
	role := strings.ToLower(strings.TrimSpace(attrValue(node, "role")))
	switch role {
	case "navigation":
		return !options.IncludeNavigation
	case "banner", "contentinfo", "complementary", "search":
		return true
	case "dialog":
		if strings.EqualFold(attrValue(node, "aria-modal"), "true") || isNoiseAttributeNode(node) {
			return true
		}
	}
	if isNoiseAttributeNode(node) {
		if options.IncludeComments && isCommentNode(node) {
			return false
		}
		if options.IncludeNavigation && isNavigationNoiseNode(node) && !isNonNavigationNoiseNode(node) {
			return false
		}
		return true
	}
	if tag == "ins" {
		class := strings.ToLower(attrValue(node, "class"))
		if strings.Contains(class, "adsbygoogle") || strings.Contains(class, "advert") {
			return true
		}
	}
	return false
}

func isHiddenNode(node *html.Node) bool {
	if hasAttr(node, "hidden") {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(attrValue(node, "aria-hidden")), "true") {
		return true
	}
	style := strings.ToLower(strings.ReplaceAll(attrValue(node, "style"), " ", ""))
	if strings.Contains(style, "display:none") || strings.Contains(style, "visibility:hidden") {
		return true
	}
	return false
}

func isNoiseAttributeNode(node *html.Node) bool {
	values := []string{
		attrValue(node, "class"),
		attrValue(node, "id"),
		attrValue(node, "aria-label"),
		attrValue(node, "data-testid"),
		attrValue(node, "data-component"),
	}
	for _, value := range values {
		if value == "" {
			continue
		}
		if noiseAttributePattern.MatchString(value) {
			return true
		}
	}
	return false
}

func isNavigationNoiseNode(node *html.Node) bool {
	values := []string{
		attrValue(node, "class"),
		attrValue(node, "id"),
		attrValue(node, "aria-label"),
		attrValue(node, "data-testid"),
		attrValue(node, "data-component"),
	}
	for _, value := range values {
		if value != "" && navigationAttributePattern.MatchString(value) {
			return true
		}
	}
	return false
}

func isNonNavigationNoiseNode(node *html.Node) bool {
	values := []string{
		attrValue(node, "class"),
		attrValue(node, "id"),
		attrValue(node, "aria-label"),
		attrValue(node, "data-testid"),
		attrValue(node, "data-component"),
	}
	for _, value := range values {
		if value != "" && nonNavigationNoisePattern.MatchString(value) {
			return true
		}
	}
	return false
}

// isCommentNode reports whether node looks like a comments/respond region.
func isCommentNode(node *html.Node) bool {
	values := []string{attrValue(node, "class"), attrValue(node, "id")}
	for _, value := range values {
		if value == "" {
			continue
		}
		lower := strings.ToLower(value)
		if strings.Contains(lower, "comment") || strings.Contains(lower, "disqus") || strings.Contains(lower, "respond") {
			return commentAttributePattern.MatchString(value) || strings.Contains(lower, "comment")
		}
	}
	role := strings.ToLower(strings.TrimSpace(attrValue(node, "role")))
	if role == "comment" {
		return true
	}
	return false
}

func hasContentAncestor(node *html.Node) bool {
	for parent := node.Parent; parent != nil; parent = parent.Parent {
		if parent.Type != html.ElementNode {
			continue
		}
		tag := strings.ToLower(parent.Data)
		if tag == "article" || tag == "main" {
			return true
		}
		if strings.EqualFold(strings.TrimSpace(attrValue(parent, "role")), "main") {
			return true
		}
	}
	return false
}

func removeNode(node *html.Node) {
	if node == nil || node.Parent == nil {
		return
	}
	parent := node.Parent
	if node.PrevSibling != nil {
		node.PrevSibling.NextSibling = node.NextSibling
	} else {
		parent.FirstChild = node.NextSibling
	}
	if node.NextSibling != nil {
		node.NextSibling.PrevSibling = node.PrevSibling
	} else {
		parent.LastChild = node.PrevSibling
	}
	node.Parent = nil
	node.PrevSibling = nil
	node.NextSibling = nil
}

func hasAncestor(node *html.Node, tags ...string) bool {
	for parent := node.Parent; parent != nil; parent = parent.Parent {
		if parent.Type != html.ElementNode {
			continue
		}
		for _, tag := range tags {
			if strings.EqualFold(parent.Data, tag) {
				return true
			}
		}
	}
	return false
}
