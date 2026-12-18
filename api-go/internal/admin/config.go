package admin

import (
	"bufio"
	"errors"
	"io"
	"net/mail"
	"net/url"
	"strings"
)

const (
	maxPasswordBytes     = 72 // bcrypt uses at most 72 bytes; longer input is refused, not truncated
	minBootstrapPassword = 12
	maxPasswordLineBytes = 256
	maxEmailBytes        = 255
)

var (
	errInvalidOrigins = errors.New("ADMIN_ORIGINS: each entry must be https://host[:port] with no path, query or credentials")
	errInvalidEmail   = errors.New("invalid e-mail address")
)

// ParseOrigins accepts a comma-separated list of https://host[:port] origins and nothing else.
// Its error never repeats the input.
func ParseOrigins(raw string) ([]string, error) {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		u, err := url.Parse(part)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil ||
			(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
			return nil, errInvalidOrigins
		}
		out = append(out, "https://"+strings.ToLower(u.Host))
	}
	if len(out) == 0 {
		return nil, errInvalidOrigins
	}
	return out, nil
}

// normalizeEmail returns the trimmed address. It accepts only a bare addr-spec: no display name, no
// inner whitespace, exactly one @, and a dotted domain.
func normalizeEmail(raw string) (string, error) {
	email := strings.TrimSpace(raw)
	if email == "" || len(email) > maxEmailBytes || strings.ContainsAny(email, " \t\r\n<>\"") ||
		strings.Count(email, "@") != 1 {
		return "", errInvalidEmail
	}
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Name != "" || addr.Address != email {
		return "", errInvalidEmail
	}
	at := strings.IndexByte(email, '@')
	local, domain := email[:at], email[at+1:]
	if local == "" || !strings.Contains(domain, ".") || strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") {
		return "", errInvalidEmail
	}
	return email, nil
}

// ReadPassword reads one line from r. The password is never taken from arguments or environment.
func ReadPassword(r io.Reader) (string, error) {
	line, err := bufio.NewReader(io.LimitReader(r, maxPasswordLineBytes)).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", errors.New("cannot read password from stdin")
	}
	pw := strings.TrimRight(line, "\r\n")
	if pw == "" {
		return "", errors.New("password line on stdin is empty")
	}
	return pw, nil
}
