package article

import "api-go/internal/model"

// Limits of contract v1. contracts/article-blocks/v1/schema.json is the source of truth.
const (
	SchemaVersion      = model.ContractVersion
	MaxBlocks          = 60
	MaxDocumentBytes   = 262144
	MaxHTMLChars       = 20000
	MaxURLBytes        = 2048
	MaxCustomCodeBytes = 100000
	MaxSearchChars     = 100000
	maxHTMLBytes       = 200000 // HTML larger than this is not sanitized; validation reports it instead
)

const maxIssues = 50 // ValidationRun::MAX_ISSUES

const (
	blockRichText          = "richText"
	blockComparisonTable   = "comparisonTable"
	blockProductCard       = "productCard"
	blockFAQ               = "faq"
	blockCTA               = "cta"
	blockCardSelector      = "cardSelector"
	blockSources           = "sources"
	blockSponsoredDisclose = "sponsoredDisclosure"
	blockCustomCode        = "customCode"
)

// blockTypes lists the block types in contract order.
var blockTypes = []string{
	blockRichText, blockComparisonTable, blockProductCard, blockFAQ, blockCTA,
	blockCardSelector, blockSources, blockSponsoredDisclose, blockCustomCode,
}

// topLevelKeys and blockKeys are the only properties the contract allows.
var (
	topLevelKeys = []string{"schema_version", "locale", "verified_at", "blocks"}
	blockKeys    = []string{"id", "type", "props"}
)

// Mode selects draft (safety only) or publication (completeness too).
type Mode uint8

const (
	Draft Mode = iota
	Publication
)

// Issue codes. These strings are the public contract shared with the PHP validator.
const (
	CodeInvalidType       = "invalid_type"
	CodeUnknownField      = "unknown_field"
	CodeMissingField      = "missing_field"
	CodeEmptyValue        = "empty_value"
	CodeTooLong           = "too_long"
	CodeTooManyItems      = "too_many_items"
	CodeTooFewItems       = "too_few_items"
	CodeInvalidEnum       = "invalid_enum"
	CodeInvalidPattern    = "invalid_pattern"
	CodeInvalidDate       = "invalid_date"
	CodeInvalidEncoding   = "invalid_encoding"
	CodeControlCharacters = "control_characters"
	CodeBadTemplate       = "bad_template"
	CodeUnsupportedSchema = "unsupported_schema_version"
	CodeUnsupportedLocale = "unsupported_locale"
	CodeLocaleMismatch    = "locale_mismatch"
	CodeUnknownBlockType  = "unknown_block_type"
	CodeDuplicateID       = "duplicate_id"
	CodeInvalidURL        = "invalid_url"
	CodeSchemeNotAllowed  = "url_scheme_not_allowed"
	CodeHTMLNotSanitized  = "html_not_sanitized"
	CodeBadReference      = "bad_reference"
	CodeCellCountMismatch = "cell_count_mismatch"
	CodeNoBlocks          = "no_blocks"
	CodeDocumentTooLarge  = "document_too_large"
)

// Issue is one validation finding. Path is a JSON pointer into the document, for example /blocks/0/props.
type Issue struct {
	Path    string
	Code    string
	Message string
}
