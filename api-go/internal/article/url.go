package article

import (
	"net/netip"
	"net/url"
	"strings"
	"unicode/utf8"
)

// CheckURL applies the URL policy of contract v1. It returns "" when the URL is acceptable, otherwise
// CodeInvalidURL or CodeSchemeNotAllowed.
//
// Accepted: absolute http:// or https:// URLs (the scheme is matched in lowercase), and site-relative paths
// with exactly one leading slash. Rejected: control characters, spaces, backslashes and Unicode spaces
// anywhere; userinfo, percent escapes and non-ASCII characters in the authority; a port that is not one to
// five digits. Longer than MaxURLBytes is rejected.
func CheckURL(raw string) string {
	if raw == "" || len(raw) > MaxURLBytes || !utf8.ValidString(raw) || containsForbiddenRune(raw) {
		return CodeInvalidURL
	}
	if strings.HasPrefix(raw, "/") {
		if strings.HasPrefix(raw, "//") {
			return CodeInvalidURL
		}
		return ""
	}
	if strings.HasPrefix(raw, "https://") || strings.HasPrefix(raw, "http://") {
		if absoluteURLOK(raw) {
			return ""
		}
		return CodeInvalidURL
	}
	if u, err := url.Parse(raw); err == nil && u.Scheme != "" && u.Scheme != "http" && u.Scheme != "https" {
		return CodeSchemeNotAllowed
	}
	return CodeInvalidURL
}

// absoluteURLOK checks an http(s) URL that already has the lowercase scheme prefix.
func absoluteURLOK(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Hostname() == "" || strings.HasSuffix(u.Host, ":") || len(u.Port()) > 5 {
		return false
	}
	if strings.HasPrefix(u.Host, "[") {
		// Bracketed hosts are IPv6 literals only; url.Parse accepts any text between the brackets.
		addr, err := netip.ParseAddr(u.Hostname())
		if err != nil || !addr.Is6() {
			return false
		}
	}
	// url.Parse decodes percent escapes and accepts any Unicode, so the authority is checked as written.
	authority := raw[strings.Index(raw, "//")+2:]
	if i := strings.IndexAny(authority, "/?#"); i >= 0 {
		authority = authority[:i]
	}
	for i := 0; i < len(authority); i++ {
		if c := authority[i]; c >= 0x80 || c == '%' {
			return false
		}
	}
	return true
}

// containsForbiddenRune reports ASCII controls, space, backslash and the Unicode spaces the JavaScript
// regex \s matches (the schema's url pattern).
func containsForbiddenRune(s string) bool {
	for _, r := range s {
		switch {
		case r <= 0x20, r == 0x7F, r == '\\':
			return true
		case r == 0xA0, r == 0x1680, r >= 0x2000 && r <= 0x200A,
			r == 0x2028, r == 0x2029, r == 0x202F, r == 0x205F, r == 0x3000, r == 0xFEFF:
			return true
		}
	}
	return false
}
