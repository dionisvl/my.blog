package article

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"api-go/internal/model"
)

// Validate reports every rule the document breaks. Draft mode checks what makes stored content unsafe
// or unrenderable. Publication mode also requires completeness: required properties, minimum counts,
// block references and cell counts. An empty expectedLocale skips the locale-match check. The result
// is capped at 50 issues, like the PHP validator. Issues are reported in a deterministic order: object
// keys are visited sorted, arrays in order.
func Validate(doc Document, mode Mode, expectedLocale string) []Issue {
	v := &validator{strict: mode == Publication, blockTypes: map[string]string{}, tableColumns: map[string][]string{}}
	if doc == nil {
		v.add("", CodeInvalidType, "Document must be an object.")
		return v.issues
	}
	if !validUTF8(doc) {
		v.add("", CodeInvalidEncoding, "Document is not valid UTF-8 JSON data.")
		return v.issues
	}
	encoded, err := Encode(doc)
	if err != nil {
		v.add("", CodeInvalidEncoding, "Document is not valid UTF-8 JSON data.")
		return v.issues
	}
	if len(encoded) > MaxDocumentBytes {
		v.add("", CodeDocumentTooLarge, fmt.Sprintf("Document exceeds %d bytes.", MaxDocumentBytes))
		return v.issues
	}
	v.topLevel(doc, expectedLocale)
	return v.issues
}

type validator struct {
	strict       bool
	issues       []Issue
	blockTypes   map[string]string   // block id -> block type
	tableColumns map[string][]string // comparisonTable id -> column ids
	selectors    []selector          // checked once every block is known
}

type selector struct {
	index int
	props map[string]any
}

func (v *validator) add(path, code, msg string) {
	if len(v.issues) < maxIssues {
		v.issues = append(v.issues, Issue{Path: path, Code: code, Message: msg})
	}
}

func (v *validator) topLevel(doc map[string]any, expectedLocale string) {
	for _, k := range sortedKeys(doc) {
		if !slices.Contains(topLevelKeys, k) {
			v.add("/"+k, CodeUnknownField, "Unknown top-level property.")
		}
	}

	v.schemaVersion(doc)
	v.locale(doc, expectedLocale)

	if raw, ok := doc["verified_at"]; ok {
		s, isStr := raw.(string)
		switch {
		case !isStr:
			v.add("/verified_at", CodeInvalidType, "verified_at must be a YYYY-MM-DD string.")
		case !validDate(s):
			v.add("/verified_at", CodeInvalidDate, "verified_at must be a real calendar date (YYYY-MM-DD).")
		}
	}

	raw, ok := doc["blocks"]
	if !ok {
		v.add("/blocks", CodeMissingField, "blocks is required.")
		return
	}
	blocks, isList := listItems(raw)
	if !isList {
		v.add("/blocks", CodeInvalidType, "blocks must be a list.")
		return
	}
	if v.strict && len(blocks) == 0 {
		v.add("/blocks", CodeNoBlocks, "A published article needs at least one block.")
	}
	if len(blocks) > MaxBlocks {
		v.add("/blocks", CodeTooManyItems, fmt.Sprintf("At most %d blocks are allowed.", MaxBlocks))
		return
	}

	seen := map[string]bool{}
	for i, b := range blocks {
		v.block(b, i, seen)
	}
	if v.strict {
		v.selectorReferences()
	}
}

func (v *validator) schemaVersion(doc map[string]any) {
	raw, ok := doc["schema_version"]
	if !ok {
		v.add("/schema_version", CodeMissingField, "schema_version is required.")
		return
	}
	n, isNumber := isInt(raw)
	switch {
	case !isNumber:
		v.add("/schema_version", CodeInvalidType, "schema_version must be an integer.")
	case n != SchemaVersion:
		v.add("/schema_version", CodeUnsupportedSchema, fmt.Sprintf("Only schema_version %d is supported.", SchemaVersion))
	}
}

func (v *validator) locale(doc map[string]any, expected string) {
	raw, ok := doc["locale"]
	s, isStr := raw.(string)
	switch {
	case !ok:
		v.add("/locale", CodeMissingField, "locale is required.")
	case !isStr:
		v.add("/locale", CodeInvalidType, "locale must be a string.")
	case !model.IsSupportedLocale(s):
		v.add("/locale", CodeUnsupportedLocale, "locale must be one of: ru, en.")
	case expected != "" && s != expected:
		v.add("/locale", CodeLocaleMismatch, fmt.Sprintf("Document locale %q does not match the locale %q.", s, expected))
	}
}

func (v *validator) block(item any, index int, seen map[string]bool) {
	path := "/blocks/" + strconv.Itoa(index)
	block, isObj := objectItem(item)
	if !isObj {
		v.add(path, CodeInvalidType, "A block must be an object.")
		return
	}
	for _, k := range sortedKeys(block) {
		if !slices.Contains(blockKeys, k) {
			v.add(path+"/"+k, CodeUnknownField, "Unknown block property.")
		}
	}

	id, hasID := v.blockID(block, path, seen)
	typ, hasType := v.blockType(block, path)

	rawProps, hasProps := block["props"]
	props, propsOK := objectItem(rawProps)
	switch {
	case !hasProps:
		v.add(path+"/props", CodeMissingField, "props is required.")
	case !propsOK:
		v.add(path+"/props", CodeInvalidType, "props must be an object.")
	}
	if !hasType || !propsOK {
		return
	}

	if hasID {
		v.blockTypes[id] = typ
	}
	v.object(props, blockSpec(typ), path+"/props")

	if typ == blockComparisonTable {
		v.comparisonTable(props, id, hasID, path+"/props")
	}
	if typ == blockCardSelector {
		v.selectors = append(v.selectors, selector{index: index, props: props})
	}
}

func (v *validator) blockID(block map[string]any, path string, seen map[string]bool) (string, bool) {
	raw, ok := block["id"]
	if !ok {
		v.add(path+"/id", CodeMissingField, "id is required.")
		return "", false
	}
	id, isStr := raw.(string)
	if !isStr || !idRe.MatchString(id) {
		v.add(path+"/id", CodeInvalidPattern, "Block id must match "+idPattern+".")
		return "", false
	}
	if seen[id] {
		v.add(path+"/id", CodeDuplicateID, fmt.Sprintf("Block id %q is used more than once.", id))
	}
	seen[id] = true
	return id, true
}

func (v *validator) blockType(block map[string]any, path string) (string, bool) {
	raw, ok := block["type"]
	if !ok {
		v.add(path+"/type", CodeMissingField, "type is required.")
		return "", false
	}
	typ, isStr := raw.(string)
	if !isStr {
		v.add(path+"/type", CodeInvalidType, "type must be a string.")
		return "", false
	}
	if !slices.Contains(blockTypes, typ) {
		v.add(path+"/type", CodeUnknownBlockType, fmt.Sprintf("Unknown block type %q.", typ))
		return "", false
	}
	return typ, true
}

func (v *validator) comparisonTable(props map[string]any, id string, hasID bool, path string) {
	var columnIDs []string
	if columns, ok := listItems(props["columns"]); ok {
		for _, c := range columns {
			if co, ok := objectItem(c); ok {
				if cid, ok := co["id"].(string); ok {
					columnIDs = append(columnIDs, cid)
				}
			}
		}
	}
	if hasID {
		v.tableColumns[id] = columnIDs
	}
	if !v.strict {
		return
	}

	rows, _ := listItems(props["rows"])
	for rowIndex, row := range rows {
		var cells any
		if ro, ok := objectItem(row); ok {
			cells = ro["cells"]
		}
		if cellList, ok := listItems(cells); ok && len(cellList) != len(columnIDs) {
			v.add(fmt.Sprintf("%s/rows/%d/cells", path, rowIndex), CodeCellCountMismatch,
				fmt.Sprintf("Expected %d cells (one per column), got %d.", len(columnIDs), len(cellList)))
		}
	}

	if cta, ok := objectItem(props["ctaRow"]); ok {
		items, _ := listItems(cta["items"])
		for itemIndex, item := range items {
			io, ok := objectItem(item)
			if !ok {
				continue
			}
			if colID, ok := io["columnId"].(string); ok && !slices.Contains(columnIDs, colID) {
				v.add(fmt.Sprintf("%s/ctaRow/items/%d/columnId", path, itemIndex), CodeBadReference,
					fmt.Sprintf("Unknown column %q.", colID))
			}
		}
	}
}

func (v *validator) selectorReferences() {
	for _, sel := range v.selectors {
		base := "/blocks/" + strconv.Itoa(sel.index) + "/props"
		target, isStr := sel.props["targetBlockId"].(string)

		var columns []string
		checkColumns := false
		if isStr {
			if v.blockTypes[target] == blockComparisonTable {
				columns = v.tableColumns[target]
				checkColumns = true
			} else {
				v.add(base+"/targetBlockId", CodeBadReference, fmt.Sprintf("%q is not a comparisonTable block of this document.", target))
			}
		}

		var optionIDs []string
		options, _ := listItems(sel.props["options"])
		for optionIndex, option := range options {
			oo, ok := objectItem(option)
			if !ok {
				continue
			}
			if oid, ok := oo["id"].(string); ok {
				optionIDs = append(optionIDs, oid)
			}
			if colID, ok := oo["columnId"].(string); ok && checkColumns && !slices.Contains(columns, colID) {
				v.add(fmt.Sprintf("%s/options/%d/columnId", base, optionIndex), CodeBadReference,
					fmt.Sprintf("Column %q does not exist in %q.", colID, target))
			}
		}

		if def, ok := sel.props["defaultOptionId"].(string); ok && !slices.Contains(optionIDs, def) {
			v.add(base+"/defaultOptionId", CodeBadReference, fmt.Sprintf("Option %q does not exist.", def))
		}
	}
}

// value checks one property against its spec.
func (v *validator) value(val any, s *spec, path string) {
	switch s.kind {
	case kText:
		v.text(val, s.max, path)
	case kTemplate:
		if v.text(val, 200, path) && !validTemplate(val.(string)) {
			v.add(path, CodeBadTemplate, "Only the {name} and {cta} placeholders are allowed.")
		}
	case kHTML:
		v.html(val, path)
	case kRaw:
		str, ok := val.(string)
		switch {
		case !ok:
			v.add(path, CodeInvalidType, "Must be a string.")
		case len(str) > s.max:
			v.add(path, CodeTooLong, fmt.Sprintf("At most %d bytes are allowed.", s.max))
		}
	case kURL:
		str, ok := val.(string)
		switch {
		case !ok:
			v.add(path, CodeInvalidType, "Expected a URL string.")
		case str == "":
			v.add(path, CodeInvalidURL, "A URL cannot be empty.")
		case len(str) > MaxURLBytes:
			v.add(path, CodeTooLong, fmt.Sprintf("URL exceeds %d characters.", MaxURLBytes))
		}
	case kBool:
		if _, ok := val.(bool); !ok {
			v.add(path, CodeInvalidType, "Expected a boolean.")
		}
	case kEnum:
		str, ok := val.(string)
		switch {
		case !ok:
			v.add(path, CodeInvalidType, "Expected a string.")
		case !slices.Contains(s.values, str):
			v.add(path, CodeInvalidEnum, "Must be one of: "+strings.Join(s.values, ", ")+".")
		}
	case kID:
		if str, ok := val.(string); !ok || !idRe.MatchString(str) {
			v.add(path, CodeInvalidPattern, "Must match "+idPattern+".")
		}
	case kDate:
		if str, ok := val.(string); !ok || !validDate(str) {
			v.add(path, CodeInvalidDate, "Must be a real calendar date (YYYY-MM-DD).")
		}
	case kList:
		v.list(val, s, path)
	case kObject:
		if o, ok := objectItem(val); ok {
			v.object(o, s, path)
		} else {
			v.add(path, CodeInvalidType, "Expected an object.")
		}
	}
}

// text reports whether val is a string within bounds, so the caller may run further checks.
func (v *validator) text(val any, limit int, path string) bool {
	str, ok := val.(string)
	switch {
	case !ok:
		v.add(path, CodeInvalidType, "Expected a string.")
		return false
	case hasControl(str):
		v.add(path, CodeControlCharacters, "Control characters are not allowed.")
		return false
	case utf8.RuneCountInString(str) > limit:
		v.add(path, CodeTooLong, fmt.Sprintf("At most %d characters are allowed.", limit))
		return false
	case v.strict && phpTrim(str) == "":
		v.add(path, CodeEmptyValue, "Must not be empty.")
		return false
	}
	return true
}

func (v *validator) html(val any, path string) {
	str, ok := val.(string)
	switch {
	case !ok:
		v.add(path, CodeInvalidType, "Expected an HTML string.")
		return
	case utf8.RuneCountInString(str) > MaxHTMLChars:
		v.add(path, CodeTooLong, fmt.Sprintf("At most %d characters are allowed.", MaxHTMLChars))
		return
	case v.strict && phpTrim(str) == "":
		v.add(path, CodeEmptyValue, "Must not be empty.")
		return
	case Sanitize(str) != str:
		v.add(path, CodeHTMLNotSanitized, "HTML contains markup outside the allow-list; run it through the sanitizer first.")
		return
	}
	for _, href := range anchorHrefs(str) {
		v.checkLink(href, path)
	}
}

func (v *validator) list(val any, s *spec, path string) {
	items, ok := listItems(val)
	switch {
	case !ok:
		v.add(path, CodeInvalidType, "Expected a list.")
		return
	case len(items) > s.max:
		v.add(path, CodeTooManyItems, fmt.Sprintf("At most %d items are allowed.", s.max))
		return
	case v.strict && len(items) < s.min:
		v.add(path, CodeTooFewItems, fmt.Sprintf("At least %d items are required.", s.min))
	}

	seen := map[string]bool{}
	for i, item := range items {
		itemPath := path + "/" + strconv.Itoa(i)
		v.value(item, s.item, itemPath)
		if !s.unique {
			continue
		}
		if io, ok := objectItem(item); ok {
			if id, ok := io["id"].(string); ok {
				if seen[id] {
					v.add(itemPath+"/id", CodeDuplicateID, fmt.Sprintf("Id %q is used more than once in this list.", id))
				}
				seen[id] = true
			}
		}
	}
}

func (v *validator) object(o map[string]any, s *spec, path string) {
	for _, k := range sortedKeys(o) {
		if !hasField(s, k) {
			v.add(path+"/"+k, CodeUnknownField, "Unknown property.")
		}
	}
	for _, f := range s.fields {
		raw, ok := o[f.name]
		if !ok {
			if f.required && v.strict {
				v.add(path+"/"+f.name, CodeMissingField, fmt.Sprintf("%q is required.", f.name))
			}
			continue
		}
		v.value(raw, f.spec, path+"/"+f.name)
	}
	if s.link != "" {
		if link, ok := o[s.link].(string); ok && link != "" {
			v.checkLink(link, path+"/"+s.link)
		}
	}
}

func hasField(s *spec, name string) bool {
	for _, f := range s.fields {
		if f.name == name {
			return true
		}
	}
	return false
}

func (v *validator) checkLink(url, path string) {
	code := CheckURL(url)
	if code == "" {
		return
	}
	msg := "Not a valid http(s) or site-relative URL."
	if code == CodeSchemeNotAllowed {
		msg = "Only http(s) and site-relative URLs are allowed."
	}
	v.add(path, code, msg)
}

const idPattern = "^[a-z][a-z0-9_-]{0,39}$"

// idRe is the block and option id pattern. RE2's $ matches only at the true end, so "faq\n" is rejected.
var idRe = regexp.MustCompile(idPattern)

// validTemplate accepts text whose only braces are complete {name} or {cta} placeholders.
func validTemplate(s string) bool {
	for i := 0; i < len(s); {
		switch {
		case strings.HasPrefix(s[i:], "{name}"):
			i += len("{name}")
		case strings.HasPrefix(s[i:], "{cta}"):
			i += len("{cta}")
		case s[i] == '{' || s[i] == '}':
			return false
		default:
			i++
		}
	}
	return true
}

// validDate accepts a real calendar date in exactly YYYY-MM-DD form.
func validDate(s string) bool {
	t, err := time.Parse("2006-01-02", s)
	return err == nil && t.Format("2006-01-02") == s
}
