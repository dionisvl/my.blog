// Package article validates, normalizes and sanitizes modular article documents
// (contracts/article-blocks/v1). It is pure: no database, no HTTP.
package article

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Document is one locale document: a JSON object decoded with json.Number for every number, so the
// lexical form survives a round trip. JSONB does not keep key order, so no code depends on it; the order
// of arrays is preserved.
type Document = map[string]any

// MaxNestingDepth is the deepest container nesting Parse accepts (PHP's json_decode default).
const MaxNestingDepth = 512

var (
	ErrDocumentTooLarge = errors.New("article: document exceeds the size limit")
	ErrTooDeep          = errors.New("article: document nesting is too deep")
	ErrInvalidUTF8      = errors.New("article: document is not valid UTF-8")
	ErrInvalidJSON      = errors.New("article: document is not valid JSON")
	ErrNotObject        = errors.New("article: document must be a JSON object")
)

// Parse decodes a document. Size, UTF-8 and nesting are checked before anything else runs, so a
// hostile payload is rejected cheaply, before normalization or validation.
func Parse(raw []byte) (Document, error) {
	if len(raw) > MaxDocumentBytes {
		return nil, ErrDocumentTooLarge
	}
	if !utf8.Valid(raw) {
		return nil, ErrInvalidUTF8
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, ErrInvalidJSON
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, ErrInvalidJSON
	}
	doc, ok := v.(map[string]any)
	if !ok {
		return nil, ErrNotObject
	}
	if depth(doc) > MaxNestingDepth {
		return nil, ErrTooDeep
	}
	return doc, nil
}

// Encode writes doc as compact JSON. Non-ASCII text stays unescaped and numbers keep their lexical form.
func Encode(doc Document) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

// validUTF8 reports whether every string in v is valid UTF-8. encoding/json would silently replace bad bytes.
func validUTF8(v any) bool {
	switch x := v.(type) {
	case string:
		return utf8.ValidString(x)
	case []any:
		for _, item := range x {
			if !validUTF8(item) {
				return false
			}
		}
	case map[string]any:
		for k, item := range x {
			if !utf8.ValidString(k) || !validUTF8(item) {
				return false
			}
		}
	}
	return true
}

// depth returns the container nesting depth of v.
func depth(v any) int {
	deepest := 0
	switch x := v.(type) {
	case []any:
		for _, item := range x {
			deepest = max(deepest, depth(item))
		}
		return deepest + 1
	case map[string]any:
		for _, item := range x {
			deepest = max(deepest, depth(item))
		}
		return deepest + 1
	}
	return 0
}

// listItems returns the items of a JSON array. An empty object counts as an empty list, as PHP's empty array does.
func listItems(v any) ([]any, bool) {
	switch x := v.(type) {
	case []any:
		return x, true
	case map[string]any:
		if len(x) == 0 {
			return nil, true
		}
	}
	return nil, false
}

// objectItem returns a JSON object. An empty array counts as an empty object, as PHP's empty array does.
func objectItem(v any) (map[string]any, bool) {
	switch x := v.(type) {
	case map[string]any:
		return x, true
	case []any:
		if len(x) == 0 {
			return map[string]any{}, true
		}
	}
	return nil, false
}

// isInt reports an integer JSON literal (no fraction or exponent) that fits int64, like PHP's is_int.
func isInt(v any) (int64, bool) {
	n, ok := v.(json.Number)
	if !ok || strings.ContainsAny(n.String(), ".eE") {
		return 0, false
	}
	i, err := strconv.ParseInt(n.String(), 10, 64)
	return i, err == nil
}

// sortedKeys gives a deterministic order for iterating an object.
func sortedKeys(m map[string]any) []string {
	return slices.Sorted(maps.Keys(m))
}

// withKey returns a copy of m with key set; the original is never modified.
func withKey(m map[string]any, key string, v any) map[string]any {
	c := maps.Clone(m)
	if c == nil {
		c = map[string]any{}
	}
	c[key] = v
	return c
}
