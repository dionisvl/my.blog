package article

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The cases below mirror RichTextSanitizerTest, UrlPolicyTest and SearchTextExtractorTest.
// Non-ASCII and invisible characters are built from code points with ch(), so the source stays ASCII.

func ch(r rune) string { return string(r) }

func TestSanitizeCases(t *testing.T) {
	tests := []struct {
		name, in, want string
	}{
		{"plain markup is kept", `<p>Hi <strong>there</strong></p>`, `<p>Hi <strong>there</strong></p>`},
		{"script is dropped with its content", `<p>a</p><script>alert(1)</script>`, `<p>a</p>`},
		{"event handler attributes are stripped", `<p onclick="x()" style="color:red">a</p>`, `<p>a</p>`},
		{"unknown wrapper is unwrapped", `<div><span>text</span></div>`, `text`},
		{"iframe is dropped", `<p>a</p><iframe src="https://evil.example.test"></iframe>`, `<p>a</p>`},
		{"javascript href unwraps the anchor", `<a href="javascript:alert(1)">click</a>`, `click`},
		{"entity-obfuscated javascript href unwraps the anchor", `<a href="jav&#x09;ascript:alert(1)">click</a>`, `click`},
		{"data url unwraps the anchor", `<a href="data:text/html;base64,AAAA">x</a>`, `x`},
		{"protocol relative href is refused", `<a href="//evil.example.test/">x</a>`, `x`},
		{"external link gets noopener", `<a href="https://docs.example.test/a">x</a>`,
			`<a href="https://docs.example.test/a" rel="noopener">x</a>`},
		{"sponsored relation survives, canonical order",
			`<a rel="sponsored nofollow" target="_BLANK" href="https://partner.example.test/a?x=1&amp;y=2">x</a>`,
			`<a href="https://partner.example.test/a?x=1&amp;y=2" rel="noopener nofollow sponsored" target="_blank">x</a>`},
		{"foreign target is dropped", `<a href="/contacts" target="evil">x</a>`, `<a href="/contacts" rel="noopener">x</a>`},
		{"text is escaped", `<p>1 &lt; 2 &amp; "3"</p>`, `<p>1 &lt; 2 &amp; &quot;3&quot;</p>`},
		{"comments are removed", `<p>a<!-- hidden --></p>`, `<p>a</p>`},
		{"forms are dropped", `<form action="/x"><input name="a"></form><p>b</p>`, `<p>b</p>`},
		{"headings and lists are allowed", `<h2>T</h2><ul><li>a</li></ul>`, `<h2>T</h2><ul><li>a</li></ul>`},
		{"empty input", ``, ``},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Sanitize(tc.in)
			assert.Equal(t, tc.want, got)
			assert.Equal(t, got, Sanitize(got), "sanitize must be idempotent")
		})
	}
}

func TestSanitizeNeverEmitsDisallowedMarkup(t *testing.T) {
	hostile := `<img src=x onerror=alert(1)><svg onload=alert(1)><math><mi xlink:href="javascript:alert(1)"></mi></math>` +
		`<p style="x" class="y" id="z" data-a="b">t</p><a href=" JaVaScRiPt:alert(1)">l</a><object data="x"></object>`
	out := strings.ToLower(Sanitize(hostile))
	for _, needle := range []string{"onerror", "onload", "javascript", "<img", "<svg", "<object", "style=", "class=", "id=", "data-"} {
		assert.NotContains(t, out, needle)
	}
}

func TestCheckURLCases(t *testing.T) {
	tests := []struct {
		name, url, want string
	}{
		{"https", "https://docs.example.test/a?b=1#c", ""},
		{"http with port", "http://docs.example.test:8080/a", ""},
		{"root relative", "/ru/post/some-slug", ""},
		{"bare slash", "/", ""},
		{"javascript", "javascript:alert(1)", CodeSchemeNotAllowed},
		{"mixed case javascript", "JaVaScRiPt:alert(1)", CodeSchemeNotAllowed},
		{"data", "data:text/html,x", CodeSchemeNotAllowed},
		{"mailto", "mailto:a@example.test", CodeSchemeNotAllowed},
		{"ftp", "ftp://example.test/x", CodeSchemeNotAllowed},
		{"protocol relative", "//evil.example.test/x", CodeInvalidURL},
		{"userinfo", "https://user:pw@docs.example.test/", CodeInvalidURL},
		{"whitespace", "https://docs.example.test/a b", CodeInvalidURL},
		{"tab inside scheme", "java\tscript:alert(1)", CodeInvalidURL},
		{"backslash", `/\evil.example.test`, CodeInvalidURL},
		{"no host", "https:///path", CodeInvalidURL},
		{"bare word", "example.test/x", CodeInvalidURL},
		{"empty", "", CodeInvalidURL},
		{"fragment only", "#top", CodeInvalidURL},
		{"uppercase scheme", "HTTPS://docs.example.test/a", CodeInvalidURL},
		{"mixed case scheme", "HtTpS://docs.example.test/a", CodeInvalidURL},
		{"nbsp inside absolute url", "https://docs.example.test/a" + ch(0xA0) + "b", CodeInvalidURL},
		{"ideographic space inside absolute url", "https://docs.example.test/a" + ch(0x3000) + "b", CodeInvalidURL},
		{"bom inside absolute url", "https://docs.example.test/a" + ch(0xFEFF), CodeInvalidURL},
		{"nbsp inside relative url", "/ru/post/" + ch(0xA0) + "slug", CodeInvalidURL},
		{"nbsp after slash", "/" + ch(0xA0), CodeInvalidURL},
		{"ideographic space inside relative url", "/a" + ch(0x3000) + "b", CodeInvalidURL},
		{"invalid utf-8", "https://docs.example.test/a\xC2", CodeInvalidURL},
		{"overlong", "https://docs.example.test/" + strings.Repeat("a", 2100), CodeInvalidURL},
		{"percent-encoded host", "https://by%62it.com/x", CodeInvalidURL},
		{"fullwidth dot host", "https://bybit" + ch(0xFF0E) + "com/x", CodeInvalidURL},
		{"ipv6 literal", "https://[::1]:8443/x", ""},
		{"port with no digits", "https://docs.example.test:/x", CodeInvalidURL},
		{"port longer than five digits", "https://docs.example.test:123456/x", CodeInvalidURL},
		{"missing hostname with a port", "https://:443/path", CodeInvalidURL},
		{"missing hostname without a path", "https://:443", CodeInvalidURL},
		{"bracketed non-address", "https://[notanip]/x", CodeInvalidURL},
		{"bracketed IPv4 address", "https://[1.2.3.4]/x", CodeInvalidURL},
		{"bracketed IPv6 without port", "https://[fe80::1]/x", ""},
		{"bracketed IPv6 with empty port", "https://[::1]:/x", CodeInvalidURL},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, CheckURL(tc.url))
		})
	}
}

func TestSearchTextCases(t *testing.T) {
	t.Run("reader-visible text only", func(t *testing.T) {
		raw := readFixtures(t, "valid")["cards-en.json"]
		doc, err := Parse(raw)
		require.NoError(t, err)
		text := SearchText(doc)

		for _, want := range []string{
			"Fixture article comparing three fictional payment cards",
			"Is verification required?",
			"Placeholder answer with emphasis.",
			"Beta Card",
			"Includes a currency spread (placeholder)",
		} {
			assert.Contains(t, text, want)
		}
		for _, forbidden := range []string{"<p>", "https://", "opt-beta"} {
			assert.NotContains(t, text, forbidden)
		}
	})

	t.Run("markup is stripped and entities decoded", func(t *testing.T) {
		doc, err := Parse([]byte(`{"blocks":[{"id":"a","type":"richText","props":{"html":"<p>1 &lt; 2</p><p>next&amp;more</p>"}}]}`))
		require.NoError(t, err)
		assert.Equal(t, "1 < 2 next&more", SearchText(doc))
	})

	t.Run("output is bounded", func(t *testing.T) {
		doc, err := Parse([]byte(`{"blocks":[{"id":"a","type":"richText","props":{"html":"<p>` +
			strings.Repeat("word ", 40000) + `</p>"}}]}`))
		require.NoError(t, err)
		assert.LessOrEqual(t, len([]rune(SearchText(doc))), MaxSearchChars)
	})

	t.Run("output is deterministic", func(t *testing.T) {
		raw := readFixtures(t, "valid")["cards-ru.json"]
		doc, err := Parse(raw)
		require.NoError(t, err)
		assert.Equal(t, SearchText(doc), SearchText(doc))
	})
}

func TestNormalizeSanitizesRichTextAndFAQAnswers(t *testing.T) {
	doc, err := Parse([]byte(`{"schema_version":1,"locale":"en","blocks":[` +
		`{"id":"a","type":"richText","props":{"html":"<p onclick=\"x\">hi</p><script>no</script>"}},` +
		`{"id":"b","type":"faq","props":{"heading":"F","items":[{"id":"q","question":"Q","answerHtml":"<em>ok</em><img src=x>"}]}},` +
		`{"id":"c","type":"customCode","props":[]}]}`))
	require.NoError(t, err)

	got, err := Encode(Normalize(doc))
	require.NoError(t, err)
	assert.JSONEq(t,
		`{"schema_version":1,"locale":"en","blocks":[`+
			`{"id":"a","type":"richText","props":{"html":"<p>hi</p>"}},`+
			`{"id":"b","type":"faq","props":{"heading":"F","items":[{"id":"q","question":"Q","answerHtml":"<em>ok</em>"}]}},`+
			`{"id":"c","type":"customCode","props":{"html":""}}]}`,
		string(got))
}
