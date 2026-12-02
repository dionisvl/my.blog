package model

import (
	"time"

	"github.com/uptrace/bun"
)

// LegalDocument is a public legal text (e.g. the privacy policy) in one locale, edited in the Symfony admin.
type LegalDocument struct {
	bun.BaseModel `bun:"table:legal_documents,alias:ld"`

	Slug      string    `bun:"slug,pk"            json:"slug"`
	Locale    string    `bun:"locale,pk"          json:"locale"`
	Title     string    `bun:"title,notnull"      json:"title"`
	BodyMD    string    `bun:"body_md,notnull"    json:"body_md"`
	Version   int       `bun:"version,notnull"    json:"version"`
	UpdatedAt time.Time `bun:"updated_at,notnull" json:"updated_at"`
}
