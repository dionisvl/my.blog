package article

// Normalize returns a copy of doc in which richText html and FAQ answerHtml are sanitized. HTML that cannot be
// sanitized (oversize, or without a fixed point) is kept unchanged, never emptied, so Validate reports it. An
// empty customCode props becomes {"html": ""}, so it stays an object. Only changed objects are copied.
func Normalize(doc Document) Document {
	if doc == nil {
		return nil
	}
	blocks, ok := listItems(doc["blocks"])
	if !ok {
		return doc
	}
	out := make([]any, len(blocks))
	for i, b := range blocks {
		out[i] = normalizeBlock(b)
	}
	return withKey(doc, "blocks", out)
}

// sanitizeField sanitizes one HTML field. When sanitizing is not possible (oversize, or no fixed point) the
// input is kept unchanged rather than emptied, so Validate reports it (too_long or html_not_sanitized).
func sanitizeField(s string) string {
	if out, ok := sanitizeChecked(s); ok {
		return out
	}
	return s
}

func normalizeBlock(item any) any {
	block, ok := item.(map[string]any)
	if !ok {
		return item
	}
	typ, _ := block["type"].(string)

	props, isObj := block["props"].(map[string]any)
	if !isObj {
		// An empty array is PHP's empty array: customCode with empty props becomes {"html": ""}.
		if arr, isArr := block["props"].([]any); isArr && len(arr) == 0 && typ == blockCustomCode {
			return withKey(block, "props", map[string]any{"html": ""})
		}
		return item
	}

	switch typ {
	case blockCustomCode:
		if len(props) == 0 {
			return withKey(block, "props", map[string]any{"html": ""})
		}
	case blockRichText:
		if html, isStr := props["html"].(string); isStr {
			return withKey(block, "props", withKey(props, "html", sanitizeField(html)))
		}
	case blockFAQ:
		items, isList := listItems(props["items"])
		if !isList || len(items) == 0 {
			break
		}
		sanitized := make([]any, len(items))
		for i, it := range items {
			sanitized[i] = it
			if io, isObj := it.(map[string]any); isObj {
				if answer, isStr := io["answerHtml"].(string); isStr {
					sanitized[i] = withKey(io, "answerHtml", sanitizeField(answer))
				}
			}
		}
		return withKey(block, "props", withKey(props, "items", sanitized))
	}
	return item
}
