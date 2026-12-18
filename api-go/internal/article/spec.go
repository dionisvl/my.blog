package article

// kind names the check applied to one property. The specs mirror ArticleDocumentValidator::blockSpec.
type kind uint8

const (
	kText kind = iota
	kTemplate
	kHTML
	kRaw
	kURL
	kBool
	kEnum
	kID
	kDate
	kList
	kObject
)

type spec struct {
	kind   kind
	max    int
	min    int
	values []string
	item   *spec
	unique bool
	fields []field
	link   string // object field whose URL must pass the URL policy
}

type field struct {
	name     string
	spec     *spec
	required bool
}

func req(name string, s *spec) field { return field{name: name, spec: s, required: true} }
func opt(name string, s *spec) field { return field{name: name, spec: s} }

func txt(max int) *spec {
	return &spec{kind: kText, max: max}
}

func rawOf(max int) *spec {
	return &spec{kind: kRaw, max: max}
}

func enumOf(values ...string) *spec {
	return &spec{kind: kEnum, values: values}
}

func listOf(item *spec, min, max int, unique bool) *spec {
	return &spec{kind: kList, item: item, min: min, max: max, unique: unique}
}

func objOf(link string, fields ...field) *spec {
	return &spec{kind: kObject, link: link, fields: fields}
}

var (
	htmlSpec     = &spec{kind: kHTML}
	templateSpec = &spec{kind: kTemplate}
	urlSpec      = &spec{kind: kURL}
	boolSpec     = &spec{kind: kBool}
	idSpec       = &spec{kind: kID}
	dateSpec     = &spec{kind: kDate}
	ratingSpec   = enumOf("good", "mixed", "bad", "neutral")
	variantSpec  = enumOf("primary", "ghost")
)

// ctaFields are the call-to-action properties shared by the cta block and the card CTAs.
func ctaFields() []field {
	return []field{req("label", txt(200)), req("url", urlSpec), req("variant", variantSpec), req("sponsored", boolSpec)}
}

// blockSpec returns the property spec of one block type. Field order matches the PHP spec, so issues
// are reported in the same order.
func blockSpec(typ string) *spec {
	switch typ {
	case blockCustomCode:
		raw := rawOf(MaxCustomCodeBytes)
		return objOf("", opt("html", raw), opt("css", raw), opt("js", raw))

	case blockRichText:
		return objOf("", req("html", htmlSpec), opt("variant", enumOf("default", "lead", "callout")))

	case blockComparisonTable:
		linkObj := objOf("url", req("url", urlSpec), req("sponsored", boolSpec))
		column := objOf("", req("id", idSpec), req("name", txt(200)), opt("subtitle", txt(500)), opt("link", linkObj))
		cell := objOf("", opt("rating", ratingSpec), req("value", txt(500)), opt("note", txt(2000)))
		row := objOf("", req("id", idSpec), req("label", txt(200)), req("cells", listOf(cell, 2, 8, false)))
		ctaItem := objOf("url", append([]field{req("columnId", idSpec)}, ctaFields()...)...)
		ctaRow := objOf("", req("label", txt(200)), req("items", listOf(ctaItem, 1, 8, false)))
		return objOf("",
			req("caption", txt(500)),
			req("criteriaLabel", txt(200)),
			opt("legend", listOf(objOf("", req("rating", ratingSpec), req("label", txt(200))), 0, 4, false)),
			req("columns", listOf(column, 2, 8, true)),
			req("rows", listOf(row, 1, 30, true)),
			opt("ctaRow", ctaRow),
		)

	case blockProductCard:
		cta := objOf("url", ctaFields()...)
		return objOf("",
			req("title", txt(200)),
			opt("badge", txt(200)),
			opt("tag", txt(200)),
			opt("summary", txt(2000)),
			opt("bullets", listOf(txt(500), 0, 10, false)),
			opt("rating", ratingSpec),
			opt("cta", cta),
			opt("secondaryCta", cta),
			opt("note", txt(500)),
		)

	case blockFAQ:
		item := objOf("", req("id", idSpec), req("question", txt(500)), req("answerHtml", htmlSpec))
		return objOf("", req("heading", txt(200)), req("items", listOf(item, 1, 30, true)))

	case blockCTA:
		return objOf("url", append(ctaFields(),
			opt("title", txt(200)),
			opt("text", txt(500)),
			opt("sticky", &spec{kind: kBool}),
		)...)

	case blockCardSelector:
		option := objOf("", req("id", idSpec), req("label", txt(200)), req("columnId", idSpec))
		labels := objOf("",
			req("selectedTable", templateSpec),
			req("stickyCaption", templateSpec),
			req("ctaAria", templateSpec),
			req("mobileHint", templateSpec),
		)
		return objOf("",
			req("heading", txt(200)),
			req("groupLabel", txt(200)),
			req("targetBlockId", idSpec),
			req("defaultOptionId", idSpec),
			req("options", listOf(option, 2, 8, true)),
			req("labels", labels),
		)

	case blockSources:
		item := objOf("url",
			req("id", idSpec),
			req("label", txt(500)),
			req("url", urlSpec),
			opt("sponsored", boolSpec),
			opt("publisher", txt(200)),
			opt("accessed_at", dateSpec),
		)
		return objOf("", req("heading", txt(200)), req("items", listOf(item, 1, 40, true)))

	case blockSponsoredDisclose:
		return objOf("learnMoreUrl",
			req("text", txt(2000)),
			opt("learnMoreLabel", txt(200)),
			opt("learnMoreUrl", urlSpec),
		)
	}
	panic("article: no spec for block type " + typ)
}
