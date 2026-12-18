package article

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"api-go/internal/model"
)

// contractDir is the shared contract, read in place; nothing is copied.
const contractDir = "../../../contracts/article-blocks/v1"

type fixtureCase struct {
	Description string          `json:"description"`
	Mode        string          `json:"mode"`
	ExpectCodes []string        `json:"expect_codes"`
	Document    json.RawMessage `json:"document"`
}

func readFixtures(t *testing.T, group string) map[string][]byte {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(contractDir, "fixtures", group, "*.json"))
	require.NoError(t, err)
	require.NotEmpty(t, files)

	out := map[string][]byte{}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		require.NoError(t, err)
		out[filepath.Base(f)] = raw
	}
	return out
}

func localeOf(doc Document) string {
	s, _ := doc["locale"].(string)
	return s
}

func codesOf(issues []Issue) []string {
	codes := make([]string, 0, len(issues))
	for _, i := range issues {
		codes = append(codes, i.Code)
	}
	return codes
}

// TestValidFixtures: every shared valid fixture passes draft and publication, and is a fixed point of Normalize.
func TestValidFixtures(t *testing.T) {
	for name, raw := range readFixtures(t, "valid") {
		t.Run(name, func(t *testing.T) {
			doc, err := Parse(raw)
			require.NoError(t, err)

			for _, mode := range []Mode{Draft, Publication} {
				assert.Empty(t, Validate(doc, mode, localeOf(doc)), "mode %d", mode)
			}

			before, err := Encode(doc)
			require.NoError(t, err)
			after, err := Encode(Normalize(doc))
			require.NoError(t, err)
			assert.Equal(t, string(before), string(after), "fixture must be a fixed point of Normalize")
		})
	}
}

// TestInvalidFixtures: every shared invalid fixture reports at least the codes it declares.
func TestInvalidFixtures(t *testing.T) {
	for name, raw := range readFixtures(t, "invalid") {
		t.Run(name, func(t *testing.T) {
			var fx fixtureCase
			require.NoError(t, json.Unmarshal(raw, &fx))
			require.Contains(t, []string{"draft", "publication"}, fx.Mode)

			doc, err := Parse(fx.Document)
			require.NoError(t, err)

			mode := Draft
			if fx.Mode == "publication" {
				mode = Publication
			}
			got := codesOf(Validate(doc, mode, ""))
			for _, want := range fx.ExpectCodes {
				assert.Contains(t, got, want, "%s (got %v)", fx.Description, got)
			}
		})
	}
}

// TestContractConstantsMatchSchema keeps the Go constants, the schema and the fixtures in sync.
func TestContractConstantsMatchSchema(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(contractDir, "schema.json"))
	require.NoError(t, err)

	var schema struct {
		Properties struct {
			SchemaVersion struct {
				Const int `json:"const"`
			} `json:"schema_version"`
			Locale struct {
				Enum []string `json:"enum"`
			} `json:"locale"`
			Blocks struct {
				MaxItems int `json:"maxItems"`
			} `json:"blocks"`
		} `json:"properties"`
		Defs struct {
			Block struct {
				Properties struct {
					Type struct {
						Enum []string `json:"enum"`
					} `json:"type"`
				} `json:"properties"`
			} `json:"block"`
		} `json:"$defs"`
	}
	require.NoError(t, json.Unmarshal(raw, &schema))

	assert.Equal(t, SchemaVersion, schema.Properties.SchemaVersion.Const)
	assert.Equal(t, []string{model.LocaleRU, model.LocaleEN}, schema.Properties.Locale.Enum)
	assert.Equal(t, MaxBlocks, schema.Properties.Blocks.MaxItems)
	assert.Equal(t, blockTypes, schema.Defs.Block.Properties.Type.Enum)
}

// TestFixturesExerciseEveryBlockType: each block type appears in at least one valid fixture.
func TestFixturesExerciseEveryBlockType(t *testing.T) {
	used := map[string]bool{}
	for _, raw := range readFixtures(t, "valid") {
		doc, err := Parse(raw)
		require.NoError(t, err)
		items, _ := listItems(doc["blocks"])
		for _, item := range items {
			typ, _ := item.(map[string]any)["type"].(string)
			used[typ] = true
		}
	}
	for _, typ := range blockTypes {
		assert.True(t, used[typ], "no valid fixture uses %s", typ)
	}
}

// TestRuAndEnFixturesShareBlockStructure: the same block ids and types in the same order.
func TestRuAndEnFixturesShareBlockStructure(t *testing.T) {
	shape := func(raw []byte) []string {
		doc, err := Parse(raw)
		require.NoError(t, err)
		items, _ := listItems(doc["blocks"])
		var out []string
		for _, item := range items {
			b := item.(map[string]any)
			id, _ := b["id"].(string)
			typ, _ := b["type"].(string)
			out = append(out, id+":"+typ)
		}
		return out
	}
	fixtures := readFixtures(t, "valid")
	assert.Equal(t, shape(fixtures["cards-ru.json"]), shape(fixtures["cards-en.json"]))
}

// blocksJSON wraps block JSON in a document with the given locale and schema version.
func blocksJSON(locale, blocks string) []byte {
	return []byte(fmt.Sprintf(`{"schema_version":1,"locale":%q,"blocks":[%s]}`, locale, blocks))
}

// TestValidationCases mirrors ArticleDocumentValidatorTest.
func TestValidationCases(t *testing.T) {
	validRich := `{"id":"b","type":"richText","props":{"html":"<p>x</p>"}}`
	tooMany := make([]string, 61)
	for i := range tooMany {
		tooMany[i] = validRich
	}
	sixtyBad := make([]string, 60)
	for i := range sixtyBad {
		sixtyBad[i] = fmt.Sprintf(`{"id":"x%d","type":"richText","props":{"html":"<p>x</p>","extra":1}}`, i)
	}

	tests := []struct {
		name     string
		doc      []byte
		mode     Mode
		locale   string
		wantNone bool
		want     []string // codes that must be present
		exact    []string // when set, the code list must equal this exactly
	}{
		{name: "draft tolerates missing required props",
			doc:  blocksJSON("en", `{"id":"faq","type":"faq","props":{"heading":"FAQ"}}`),
			mode: Draft, locale: "en", wantNone: true},
		{name: "publication requires the missing props",
			doc:  blocksJSON("en", `{"id":"faq","type":"faq","props":{"heading":"FAQ"}}`),
			mode: Publication, locale: "en", want: []string{CodeMissingField}},
		{name: "publication requires at least one block",
			doc:  blocksJSON("ru", ``),
			mode: Draft, locale: "ru", wantNone: true},
		{name: "publication rejects an empty block list",
			doc:  blocksJSON("ru", ``),
			mode: Publication, locale: "ru", want: []string{CodeNoBlocks}},
		{name: "locale must match the expected locale",
			doc:  blocksJSON("en", validRich),
			mode: Publication, locale: "ru", exact: []string{CodeLocaleMismatch}},
		{name: "more than sixty blocks is rejected",
			doc:  blocksJSON("en", strings.Join(tooMany, ",")),
			mode: Draft, locale: "en", want: []string{CodeTooManyItems}},
		{name: "impossible calendar date is rejected",
			doc:  []byte(`{"schema_version":1,"locale":"en","verified_at":"2026-02-31","blocks":[` + validRich + `]}`),
			mode: Draft, locale: "en", want: []string{CodeInvalidDate}},
		{name: "explicitly sponsored source is accepted",
			doc: []byte(`{"schema_version":1,"locale":"en","verified_at":"2026-11-03","blocks":[` +
				`{"id":"disclosure","type":"sponsoredDisclosure","props":{"text":"This article contains sponsored links."}},` +
				`{"id":"sources","type":"sources","props":{"heading":"Sources","items":[` +
				`{"id":"issuer","label":"Issuer terms","url":"https://partner.example.test/help","sponsored":true}]}}]}`),
			mode: Publication, locale: "en", wantNone: true},
		{name: "empty sponsored cta url is rejected",
			doc:  blocksJSON("en", `{"id":"go","type":"cta","props":{"label":"Go","url":"","variant":"primary","sponsored":true}}`),
			mode: Publication, locale: "en", want: []string{CodeInvalidURL}},
		{name: "block id with a trailing newline is rejected",
			doc:  blocksJSON("en", `{"id":"faq\n","type":"faq","props":{"heading":"FAQ"}}`),
			mode: Draft, locale: "en", want: []string{CodeInvalidPattern}},
		{name: "source item id with a trailing newline is rejected",
			doc: blocksJSON("en", `{"id":"sources","type":"sources","props":{"heading":"Sources",`+
				`"items":[{"id":"issuer\n","label":"Issuer terms","url":"https://example.test/help"}]}}`),
			mode: Draft, locale: "en", want: []string{CodeInvalidPattern}},
		{name: "a document without blocks reports only the missing field",
			doc:  []byte(`{"schema_version":1,"locale":"en"}`),
			mode: Draft, locale: "en", exact: []string{CodeMissingField}},
		{name: "issues are capped at fifty",
			doc:  blocksJSON("en", strings.Join(sixtyBad, ",")),
			mode: Draft, locale: "en", want: []string{CodeUnknownField}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			doc, err := Parse(tc.doc)
			require.NoError(t, err)
			issues := Validate(doc, tc.mode, tc.locale)
			codes := codesOf(issues)

			if tc.wantNone {
				assert.Empty(t, issues, "got %v", codes)
			}
			for _, c := range tc.want {
				assert.Contains(t, codes, c)
			}
			if tc.exact != nil {
				assert.Equal(t, tc.exact, codes)
			}
			if tc.name == "issues are capped at fifty" {
				assert.Len(t, issues, maxIssues)
			}
		})
	}
}

// TestLocaleMismatchOnFixture mirrors the minimal-en fixture checked against ru.
func TestLocaleMismatchOnFixture(t *testing.T) {
	raw := readFixtures(t, "valid")["minimal-en.json"]
	doc, err := Parse(raw)
	require.NoError(t, err)
	assert.Equal(t, []string{CodeLocaleMismatch}, codesOf(Validate(doc, Publication, model.LocaleRU)))
}
