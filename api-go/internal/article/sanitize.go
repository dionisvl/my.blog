package article

import (
	"slices"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

const (
	sanitizeMaxDepth  = 12
	sanitizeMaxPasses = 3
)

// replacementChar substitutes invalid UTF-8 bytes (U+FFFD), built from its code point so the source stays ASCII.
var replacementChar = string(rune(0xFFFD))

var (
	allowedTags = setOf("p", "br", "strong", "b", "em", "i", "u", "ul", "ol", "li", "a",
		"h2", "h3", "h4", "blockquote", "code", "pre")
	// Elements removed together with their content.
	dropWithContent = setOf("script", "style", "iframe", "frame", "frameset", "object", "embed", "applet",
		"noscript", "template", "svg", "math", "head", "title", "link", "meta", "base", "form", "input",
		"button", "select", "textarea", "audio", "video", "canvas", "dialog")
	// Kept link relations, in output order. noopener is always emitted.
	extraRelTokens = []string{"noreferrer", "nofollow", "sponsored"}

	escaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;")
)

func setOf(names ...string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	return m
}

// Sanitize rebuilds an HTML fragment from an allow-list: only the tags in allowedTags survive, with
// attributes rebuilt from scratch (links keep a checked href, rel and target). A stored fragment is valid
// only when Sanitize(s) == s. Sanitize never returns the input: when the input is larger than maxHTMLBytes,
// or does not reach a fixed point, the result is "" so no untrusted markup can leak through.
func Sanitize(input string) string {
	out, _ := sanitizeChecked(input)
	return out
}

// sanitizeChecked returns the sanitized fragment and true, or "" and false when the input is oversize or
// does not stabilize within sanitizeMaxPasses.
func sanitizeChecked(input string) (string, bool) {
	if len(input) > maxHTMLBytes {
		return "", false
	}
	current := input
	for pass := 0; pass < sanitizeMaxPasses; pass++ {
		next, ok := sanitizeOnce(current)
		if !ok {
			return "", false
		}
		if next == current {
			return next, true
		}
		current = next
	}
	return "", false
}

func sanitizeOnce(s string) (string, bool) {
	if phpTrim(s) == "" {
		return "", true
	}
	nodes, err := html.ParseFragment(strings.NewReader(strings.ToValidUTF8(s, replacementChar)), bodyContext())
	if err != nil {
		return "", false
	}
	var b strings.Builder
	for _, n := range nodes {
		b.WriteString(renderNode(n, 0))
	}
	return phpTrim(b.String()), true
}

// bodyContext parses the fragment as body content, the same context the PHP sanitizer wraps it in.
func bodyContext() *html.Node {
	return &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body}
}

func renderNode(n *html.Node, depth int) string {
	switch n.Type {
	case html.TextNode:
		return escape(n.Data)
	case html.ElementNode:
		return renderElement(n, depth)
	}
	return "" // comments and doctypes are dropped
}

func renderChildren(n *html.Node, depth int) string {
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		b.WriteString(renderNode(c, depth))
	}
	return b.String()
}

func renderElement(n *html.Node, depth int) string {
	tag := n.Data
	if dropWithContent[tag] {
		return ""
	}
	if depth >= sanitizeMaxDepth {
		return escape(textContent(n))
	}
	inner := renderChildren(n, depth+1)
	if tag == "a" {
		return renderLink(n, inner)
	}
	if !allowedTags[tag] {
		return inner // unknown wrappers are unwrapped
	}
	if tag == "br" {
		return "<br>"
	}
	return "<" + tag + ">" + inner + "</" + tag + ">"
}

// renderLink keeps an anchor only when its href passes the URL policy; otherwise it keeps the text.
func renderLink(n *html.Node, inner string) string {
	href := phpTrim(attr(n, "href"))
	if href == "" || CheckURL(href) != "" {
		return inner
	}

	given := strings.Fields(strings.ToLower(attr(n, "rel")))
	rel := []string{"noopener"}
	for _, token := range extraRelTokens {
		if slices.Contains(given, token) {
			rel = append(rel, token)
		}
	}

	out := ` href="` + escape(href) + `" rel="` + strings.Join(rel, " ") + `"`
	if strings.ToLower(phpTrim(attr(n, "target"))) == "_blank" {
		out += ` target="_blank"`
	}
	return "<a" + out + ">" + inner + "</a>"
}

// escape removes control characters and then escapes the five HTML-special characters, as PHP's
// htmlspecialchars does with ENT_QUOTES|ENT_HTML5.
func escape(s string) string {
	s = strings.Map(func(r rune) rune {
		if isControl(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, replacementChar))
	return escaper.Replace(s)
}

func isControl(r rune) bool {
	return (r >= 0x00 && r <= 0x08) || r == 0x0B || r == 0x0C || (r >= 0x0E && r <= 0x1F) || r == 0x7F
}

func hasControl(s string) bool {
	for _, r := range s {
		if isControl(r) {
			return true
		}
	}
	return false
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func textContent(n *html.Node) string {
	if n.Type == html.TextNode {
		return n.Data
	}
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		b.WriteString(textContent(c))
	}
	return b.String()
}

// phpTrim trims the characters PHP's trim() removes by default.
func phpTrim(s string) string {
	return strings.Trim(s, " \t\n\r\x00\x0B")
}

// anchorHrefs returns the href of every anchor in an already sanitized fragment.
func anchorHrefs(s string) []string {
	var hrefs []string
	z := html.NewTokenizer(strings.NewReader(s))
	for {
		switch z.Next() {
		case html.ErrorToken:
			return hrefs
		case html.StartTagToken, html.SelfClosingTagToken:
			name, hasAttr := z.TagName()
			if string(name) != "a" || !hasAttr {
				continue
			}
			for hasAttr {
				var key, val []byte
				key, val, hasAttr = z.TagAttr()
				if string(key) == "href" {
					hrefs = append(hrefs, string(val))
				}
			}
		}
	}
}

// textOf returns the text of an HTML fragment with entities decoded once and tags removed.
func textOf(s string) string {
	z := html.NewTokenizer(strings.NewReader(s))
	var b strings.Builder
	for {
		switch z.Next() {
		case html.ErrorToken:
			return b.String()
		case html.TextToken:
			b.Write(z.Text())
		}
	}
}

var blockTagReplacer = strings.NewReplacer(
	"<p>", " ", "</p>", " ", "<br>", " ", "</br>", " ", "<ul>", " ", "</ul>", " ",
	"<ol>", " ", "</ol>", " ", "<li>", " ", "</li>", " ", "<h2>", " ", "</h2>", " ",
	"<h3>", " ", "</h3>", " ", "<h4>", " ", "</h4>", " ", "<blockquote>", " ",
	"</blockquote>", " ", "<pre>", " ", "</pre>", " ",
)

// htmlToText flattens sanitized HTML to text. Block tags separate words; inline tags do not.
func htmlToText(s string) string {
	return textOf(blockTagReplacer.Replace(s))
}
