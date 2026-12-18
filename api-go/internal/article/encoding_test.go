package article

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRoundTripKeepsSemanticsBlockOrderAndNumbers: a document survives Encode and Parse unchanged, arrays keep
// their order, and numbers keep their exact lexical form (JSONB does not keep object key order).
func TestRoundTripKeepsSemanticsBlockOrderAndNumbers(t *testing.T) {
	for name, raw := range readFixtures(t, "valid") {
		t.Run(name, func(t *testing.T) {
			doc, err := Parse(raw)
			require.NoError(t, err)

			encoded, err := Encode(doc)
			require.NoError(t, err)
			again, err := Parse(encoded)
			require.NoError(t, err)
			assert.Equal(t, doc, again, "semantic round trip")

			items, _ := listItems(doc["blocks"])
			encodedItems, _ := listItems(again["blocks"])
			assert.Equal(t, shapeOf(items), shapeOf(encodedItems), "block order")
		})
	}
}

func shapeOf(items []any) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		b := it.(map[string]any)
		id, _ := b["id"].(string)
		out = append(out, id)
	}
	return out
}

func TestNumbersKeepTheirLexicalForm(t *testing.T) {
	doc, err := Parse([]byte(`{"n":1.0,"big":12345678901234567890,"e":1e3,"neg":-0}`))
	require.NoError(t, err)
	encoded, err := Encode(doc)
	require.NoError(t, err)
	for _, lexical := range []string{`"n":1.0`, `"big":12345678901234567890`, `"e":1e3`, `"neg":-0`} {
		assert.Contains(t, string(encoded), lexical)
	}
	assert.Equal(t, int64(0), mustInt(t, doc["neg"]), "neg parses as the integer 0 for is_int-style checks")
}

func mustInt(t *testing.T, v any) int64 {
	t.Helper()
	n, ok := isInt(v)
	require.True(t, ok)
	return n
}

func TestParseRejectsBadInput(t *testing.T) {
	deep := strings.Repeat("[", MaxNestingDepth+1) + strings.Repeat("]", MaxNestingDepth+1)
	tests := []struct {
		name string
		raw  []byte
		want error
	}{
		{"oversize is refused before decoding", []byte(`{"x":"` + strings.Repeat("a", MaxDocumentBytes) + `"}`), ErrDocumentTooLarge},
		{"invalid utf-8", []byte("{\"x\":\"\xC2\"}"), ErrInvalidUTF8},
		{"trailing data", []byte(`{} {}`), ErrInvalidJSON},
		{"truncated", []byte(`{"x":`), ErrInvalidJSON},
		{"top-level array", []byte(`[]`), ErrNotObject},
		{"nesting beyond the limit", []byte(`{"x":` + deep + `}`), ErrTooDeep},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse(tc.raw)
			assert.ErrorIs(t, err, tc.want)
		})
	}
}

// TestOversizeHTMLIsReportedNotEmptied: HTML above the sanitizer limit is left untouched by Normalize and
// reported by Validate as too_long, instead of being silently replaced with "".
func TestOversizeHTMLIsReportedNotEmptied(t *testing.T) {
	big := "<p>" + strings.Repeat("a", maxHTMLBytes) + "</p>"
	assert.Empty(t, Sanitize(big), "the exported sanitizer never returns oversize input")

	raw, err := json.Marshal(map[string]any{
		"schema_version": 1, "locale": "en",
		"blocks": []any{map[string]any{"id": "b", "type": "richText", "props": map[string]any{"html": big}}},
	})
	require.NoError(t, err)
	doc, err := Parse(raw)
	require.NoError(t, err)

	normalized := Normalize(doc)
	items, _ := listItems(normalized["blocks"])
	props := items[0].(map[string]any)["props"].(map[string]any)
	assert.Equal(t, big, props["html"], "normalize must not empty oversize HTML")
	assert.Contains(t, codesOf(Validate(normalized, Draft, "en")), CodeTooLong)
}
